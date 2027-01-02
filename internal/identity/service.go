package identity

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net/mail"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nusantara-finance/nusantara-finance/internal/platform/config"
)

var (
	ErrInvalidCredentials = errors.New("invalid credentials")
	ErrLocked             = errors.New("account temporarily locked")
	ErrInvalidToken       = errors.New("invalid or expired token")
	ErrMFARequired        = errors.New("valid multi-factor code required")
	ErrForbidden          = errors.New("forbidden")
	ErrConflict           = errors.New("conflict")
	ErrResetDelivery      = errors.New("password reset delivery failed")
)

// PasswordResetNotifier delivers a one-time password-reset token to the
// account's verified email address through the configured transport.
type PasswordResetNotifier interface {
	NotifyPasswordReset(ctx context.Context, to, token string) error
}

// Service implements PostgreSQL-backed identity state and token flows.
type Service struct {
	db            *pgxpool.Pool
	cfg           config.IdentityConfig
	dummyHash     string
	resetNotifier PasswordResetNotifier
}

// SetPasswordResetNotifier wires the delivery adapter used by StartPasswordReset.
func (s *Service) SetPasswordResetNotifier(notifier PasswordResetNotifier) {
	s.resetNotifier = notifier
}

func NewService(db *pgxpool.Pool, cfg config.IdentityConfig) (*Service, error) {
	if db == nil {
		return nil, errors.New("identity database is required")
	}
	if len(cfg.JWTSecret) < 32 || len(cfg.TokenPepper) < 16 {
		return nil, errors.New("identity signing and pepper secrets are not configured")
	}
	dummy, err := HashPassword("constant-time-unknown-account-password")
	if err != nil {
		return nil, err
	}
	return &Service{db: db, cfg: cfg, dummyHash: dummy}, nil
}

// TokenPair contains credentials returned once to the client.
type TokenPair struct {
	AccessToken  string `json:"accessToken"`
	RefreshToken string `json:"refreshToken"`
	TokenType    string `json:"tokenType"`
	ExpiresIn    int64  `json:"expiresIn"`
	SessionID    string `json:"sessionId"`
}

type User struct {
	ID         string `json:"id"`
	Email      string `json:"email"`
	TenantID   string `json:"tenantId,omitempty"`
	Status     string `json:"status"`
	MFAEnabled bool   `json:"mfaEnabled"`
}

// Register creates a local account and grants only CUSTOMER.
func (s *Service) Register(ctx context.Context, email, password string) (User, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	if _, err := mail.ParseAddress(email); err != nil || len(email) > 254 {
		return User{}, ErrInvalidCredentials
	}
	hash, err := HashPassword(password)
	if err != nil {
		return User{}, err
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return User{}, err
	}
	defer tx.Rollback(ctx)
	var user User
	err = tx.QueryRow(ctx, `INSERT INTO identity.users(email,password_hash,status) VALUES($1,$2,'active') RETURNING id::text,email,coalesce(tenant_id::text,''),status,mfa_enabled`, email, hash).Scan(&user.ID, &user.Email, &user.TenantID, &user.Status, &user.MFAEnabled)
	if err != nil {
		return User{}, fmt.Errorf("create user: %w", err)
	}
	_, err = tx.Exec(ctx, `INSERT INTO identity.user_roles(user_id,role_id) SELECT $1,r.id FROM identity.roles r WHERE r.code='CUSTOMER'`, user.ID)
	if err != nil {
		return User{}, err
	}
	if err = audit(ctx, tx, user.ID, "identity.user.registered", "user", user.ID, "", nil); err != nil {
		return User{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return User{}, err
	}
	return user, nil
}

// Login checks lockout, Argon2id credentials, and optional TOTP before issuing a session.
func (s *Service) Login(ctx context.Context, email, password, mfaCode, deviceLabel, fingerprint, ip, userAgent string) (TokenPair, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	var id, hash, status string
	var tenant *string
	var locked *time.Time
	var mfa bool
	err := s.db.QueryRow(ctx, `SELECT id::text,coalesce(password_hash,''),status,tenant_id::text,locked_until,mfa_enabled FROM identity.users WHERE email_normalized=$1`, email).Scan(&id, &hash, &status, &tenant, &locked, &mfa)
	if errors.Is(err, pgx.ErrNoRows) {
		_ = VerifyPassword(password, s.dummyHash)
		return TokenPair{}, ErrInvalidCredentials
	}
	if err != nil {
		return TokenPair{}, err
	}
	if status != "active" || (locked != nil && locked.After(time.Now())) {
		return TokenPair{}, ErrLocked
	}
	if hash == "" || !VerifyPassword(password, hash) {
		if hash == "" {
			_ = VerifyPassword(password, s.dummyHash)
		}
		s.recordFailedLogin(ctx, id)
		return TokenPair{}, ErrInvalidCredentials
	}
	if mfa {
		if mfaCode == "" {
			return TokenPair{}, ErrMFARequired
		}
		if err := s.verifyMFA(ctx, id, mfaCode); err != nil {
			s.recordFailedLogin(ctx, id)
			return TokenPair{}, ErrMFARequired
		}
	}
	return s.issueSession(ctx, id, tenantValue(tenant), deviceLabel, fingerprint, ip, userAgent)
}

func (s *Service) recordFailedLogin(ctx context.Context, id string) {
	_, _ = s.db.Exec(ctx, `UPDATE identity.users SET failed_login_count=CASE WHEN failed_login_count+1 >= $2 THEN 0 ELSE failed_login_count+1 END,locked_until=CASE WHEN failed_login_count+1 >= $2 THEN now()+$3::interval ELSE locked_until END,updated_at=now() WHERE id=$1::uuid`, id, s.cfg.LockoutAttempts, s.cfg.LockoutDuration.String())
	_, _ = s.db.Exec(ctx, `INSERT INTO audit.events(actor_user_id,event_type,resource_type,resource_id) VALUES($1::uuid,'identity.login.failed','user',$1)`, id)
}

func (s *Service) issueSession(ctx context.Context, userID, tenantID, deviceLabel, fingerprint, ip, userAgent string) (TokenPair, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return TokenPair{}, err
	}
	defer tx.Rollback(ctx)
	_, err = tx.Exec(ctx, `UPDATE identity.users SET failed_login_count=0,locked_until=NULL WHERE id=$1::uuid`, userID)
	if err != nil {
		return TokenPair{}, err
	}
	var deviceID any
	if fingerprint != "" {
		if strings.TrimSpace(deviceLabel) == "" {
			deviceLabel = "Unlabeled device"
		}
		err = tx.QueryRow(ctx, `INSERT INTO identity.devices(user_id,tenant_id,label,fingerprint_hash) VALUES($1::uuid,nullif($2,'')::uuid,$3,$4) ON CONFLICT(user_id,fingerprint_hash) DO UPDATE SET label=excluded.label,revoked_at=NULL RETURNING id`, userID, tenantID, deviceLabel, HashFingerprint(s.cfg.TokenPepper, fingerprint)).Scan(&deviceID)
		if err != nil {
			return TokenPair{}, err
		}
	}
	sessionID := uuid.NewString()
	expires := time.Now().UTC().Add(s.cfg.SessionTTL)
	_, err = tx.Exec(ctx, `INSERT INTO identity.sessions(id,user_id,tenant_id,device_id,expires_at,ip_hash,user_agent_hash) VALUES($1::uuid,$2::uuid,nullif($3,'')::uuid,$4,$5,$6,$7)`, sessionID, userID, tenantID, deviceID, expires, HashFingerprint(s.cfg.TokenPepper, ip), HashFingerprint(s.cfg.TokenPepper, userAgent))
	if err != nil {
		return TokenPair{}, err
	}
	refresh, err := RandomToken(48)
	if err != nil {
		return TokenPair{}, err
	}
	_, err = tx.Exec(ctx, `INSERT INTO identity.refresh_tokens(session_id,token_hash,expires_at) VALUES($1::uuid,$2,$3)`, sessionID, TokenHash(s.cfg.TokenPepper, refresh), time.Now().UTC().Add(s.cfg.RefreshTTL))
	if err != nil {
		return TokenPair{}, err
	}
	if err = audit(ctx, tx, userID, "identity.session.created", "session", sessionID, "", nil); err != nil {
		return TokenPair{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return TokenPair{}, err
	}
	access, err := SignAccess(s.cfg.JWTSecret, s.cfg.Issuer, s.cfg.Audience, userID, sessionID, tenantID, s.cfg.AccessTTL)
	if err != nil {
		return TokenPair{}, err
	}
	return TokenPair{AccessToken: access, RefreshToken: refresh, TokenType: "Bearer", ExpiresIn: int64(s.cfg.AccessTTL.Seconds()), SessionID: sessionID}, nil
}

// Refresh rotates a refresh token exactly once. Reuse revokes the entire session.
func (s *Service) Refresh(ctx context.Context, raw string) (TokenPair, error) {
	if raw == "" {
		return TokenPair{}, ErrInvalidToken
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return TokenPair{}, err
	}
	defer tx.Rollback(ctx)
	var tokenID, sessionID, userID, tenantID, userStatus string
	var consumed *time.Time
	var expires, sessionExpires time.Time
	var revoked *time.Time
	err = tx.QueryRow(ctx, `SELECT rt.id::text,rt.session_id::text,s.user_id::text,coalesce(s.tenant_id::text,''),rt.consumed_at,rt.expires_at,s.revoked_at,s.expires_at,u.status FROM identity.refresh_tokens rt JOIN identity.sessions s ON s.id=rt.session_id JOIN identity.users u ON u.id=s.user_id WHERE rt.token_hash=$1 FOR UPDATE OF rt,s`, TokenHash(s.cfg.TokenPepper, raw)).Scan(&tokenID, &sessionID, &userID, &tenantID, &consumed, &expires, &revoked, &sessionExpires, &userStatus)
	if err != nil {
		return TokenPair{}, ErrInvalidToken
	}
	if revoked != nil || expires.Before(time.Now()) || !sessionExpires.After(time.Now()) || userStatus != "active" {
		return TokenPair{}, ErrInvalidToken
	}
	if consumed != nil {
		_, _ = tx.Exec(ctx, `UPDATE identity.sessions SET revoked_at=now(),revoke_reason='refresh_token_reuse' WHERE id=$1::uuid AND revoked_at IS NULL`, sessionID)
		_, _ = tx.Exec(ctx, `UPDATE identity.refresh_tokens SET revoked_at=now() WHERE session_id=$1::uuid AND revoked_at IS NULL`, sessionID)
		_ = audit(ctx, tx, userID, "identity.refresh.reuse_detected", "session", sessionID, "", nil)
		_ = tx.Commit(ctx)
		return TokenPair{}, ErrInvalidToken
	}
	refresh, err := RandomToken(48)
	if err != nil {
		return TokenPair{}, err
	}
	_, err = tx.Exec(ctx, `UPDATE identity.refresh_tokens SET consumed_at=now() WHERE id=$1::uuid`, tokenID)
	if err != nil {
		return TokenPair{}, err
	}
	_, err = tx.Exec(ctx, `INSERT INTO identity.refresh_tokens(session_id,token_hash,parent_id,expires_at) VALUES($1::uuid,$2,$3::uuid,$4)`, sessionID, TokenHash(s.cfg.TokenPepper, refresh), tokenID, time.Now().UTC().Add(s.cfg.RefreshTTL))
	if err != nil {
		return TokenPair{}, err
	}
	_, err = tx.Exec(ctx, `UPDATE identity.sessions SET last_seen_at=now() WHERE id=$1::uuid`, sessionID)
	if err != nil {
		return TokenPair{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return TokenPair{}, err
	}
	access, err := SignAccess(s.cfg.JWTSecret, s.cfg.Issuer, s.cfg.Audience, userID, sessionID, tenantID, s.cfg.AccessTTL)
	if err != nil {
		return TokenPair{}, err
	}
	return TokenPair{AccessToken: access, RefreshToken: refresh, TokenType: "Bearer", ExpiresIn: int64(s.cfg.AccessTTL.Seconds()), SessionID: sessionID}, nil
}

// ValidatePrincipal confirms a signed principal still has an active server-side session.
func (s *Service) ValidatePrincipal(ctx context.Context, raw string) (Principal, error) {
	p, err := VerifyAccess(s.cfg.JWTSecret, s.cfg.Issuer, s.cfg.Audience, raw)
	if err != nil {
		return Principal{}, ErrInvalidToken
	}
	ok, err := s.SessionActive(ctx, p.UserID, p.SessionID)
	if err != nil || !ok {
		return Principal{}, ErrInvalidToken
	}
	return p, nil
}

// SessionActive reports whether a server-side session is still live for an
// active user. It lets transports that receive only verified session variables
// (such as the Hasura Action webhook) re-check revocation on every call.
func (s *Service) SessionActive(ctx context.Context, userID, sessionID string) (bool, error) {
	if _, err := uuid.Parse(userID); err != nil {
		return false, nil
	}
	if _, err := uuid.Parse(sessionID); err != nil {
		return false, nil
	}
	var ok bool
	err := s.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM identity.sessions s JOIN identity.users u ON u.id=s.user_id WHERE s.id=$1::uuid AND s.user_id=$2::uuid AND s.revoked_at IS NULL AND s.expires_at>now() AND u.status='active')`, sessionID, userID).Scan(&ok)
	if err != nil {
		return false, err
	}
	return ok, nil
}

func (s *Service) RevokeSession(ctx context.Context, p Principal, sessionID string) error {
	if sessionID == "" {
		sessionID = p.SessionID
	}
	var owner, targetTenant string
	err := s.db.QueryRow(ctx, `SELECT s.user_id::text, coalesce(u.tenant_id::text,'') FROM identity.sessions s JOIN identity.users u ON u.id = s.user_id WHERE s.id=$1::uuid`, sessionID).Scan(&owner, &targetTenant)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrInvalidToken
	}
	if err != nil {
		return err
	}
	if owner != p.UserID {
		allowed, e := s.HasPermission(ctx, p, "identity.sessions.revoke", sessionID, owner, targetTenant)
		if e != nil {
			return e
		}
		if !allowed {
			return ErrForbidden
		}
	}
	_, err = s.db.Exec(ctx, `UPDATE identity.sessions SET revoked_at=coalesce(revoked_at,now()),revoke_reason='user_revoked' WHERE id=$1::uuid`, sessionID)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(ctx, `UPDATE identity.refresh_tokens SET revoked_at=coalesce(revoked_at,now()) WHERE session_id=$1::uuid`, sessionID)
	if err != nil {
		return err
	}
	return s.auditStandalone(ctx, p.UserID, "identity.session.revoked", "session", sessionID, p.TenantID, nil)
}

type Session struct {
	ID          string     `json:"id"`
	DeviceLabel string     `json:"deviceLabel,omitempty"`
	CreatedAt   time.Time  `json:"createdAt"`
	LastSeenAt  time.Time  `json:"lastSeenAt"`
	ExpiresAt   time.Time  `json:"expiresAt"`
	RevokedAt   *time.Time `json:"revokedAt,omitempty"`
}

func (s *Service) Sessions(ctx context.Context, p Principal) ([]Session, error) {
	rows, err := s.db.Query(ctx, `SELECT se.id::text,coalesce(d.label,''),se.created_at,se.last_seen_at,se.expires_at,se.revoked_at FROM identity.sessions se LEFT JOIN identity.devices d ON d.id=se.device_id WHERE se.user_id=$1::uuid ORDER BY se.created_at DESC LIMIT 100`, p.UserID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Session, 0)
	for rows.Next() {
		var item Session
		if err = rows.Scan(&item.ID, &item.DeviceLabel, &item.CreatedAt, &item.LastSeenAt, &item.ExpiresAt, &item.RevokedAt); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}
func (s *Service) RevokeDevice(ctx context.Context, p Principal, deviceID string) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var id string
	err = tx.QueryRow(ctx, `UPDATE identity.devices SET revoked_at=coalesce(revoked_at,now()) WHERE id=$1::uuid AND user_id=$2::uuid RETURNING id::text`, deviceID, p.UserID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrForbidden
	}
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE identity.sessions SET revoked_at=coalesce(revoked_at,now()),revoke_reason='device_revoked' WHERE device_id=$1::uuid AND revoked_at IS NULL`, id)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE identity.refresh_tokens rt SET revoked_at=coalesce(rt.revoked_at,now()) FROM identity.sessions se WHERE rt.session_id=se.id AND se.device_id=$1::uuid`, id)
	if err != nil {
		return err
	}
	if err = audit(ctx, tx, p.UserID, "identity.device.revoked", "device", id, "", nil); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Service) HasPermission(ctx context.Context, p Principal, permission, resourceID, ownerID, tenantID string) (bool, error) {
	if ownerID != "" && ownerID == p.UserID && (permission == "profile.read.self" || permission == "profile.update.self") {
		return true, nil
	}
	if p.TenantID != tenantID {
		return false, nil
	}
	var allowed bool
	err := s.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM identity.user_roles ur JOIN identity.role_permissions rp ON rp.role_id=ur.role_id JOIN identity.permissions pe ON pe.id=rp.permission_id JOIN identity.sessions se ON se.user_id=ur.user_id WHERE ur.user_id=$1::uuid AND pe.code=$2 AND se.id=$3::uuid AND se.revoked_at IS NULL AND (ur.tenant_id IS NULL OR ur.tenant_id=nullif($4,'')::uuid) AND (ur.expires_at IS NULL OR ur.expires_at>now()))`, p.UserID, permission, p.SessionID, tenantID).Scan(&allowed)
	return allowed, err
}

// AuthorizeResource applies default-deny tenant and resource ownership checks.
// Domain handlers should pass tenant and owner values loaded from trusted data,
// never values copied from a client's role or ownership claims.
func (s *Service) AuthorizeResource(ctx context.Context, p Principal, permission, resourceID, ownerID, resourceTenantID string) error {
	if resourceTenantID != p.TenantID {
		return ErrForbidden
	}
	if ownerID == p.UserID && (permission == "profile.read.self" || permission == "profile.update.self") {
		return nil
	}
	allowed, err := s.HasPermission(ctx, p, permission, resourceID, ownerID, resourceTenantID)
	if err != nil {
		return err
	}
	if !allowed {
		return ErrForbidden
	}
	return nil
}

// StartPasswordReset creates a short-lived one-use reset token, stores only its
// keyed hash, and hands the raw token to the configured delivery adapter. The
// raw token is returned to in-process callers (tests/diagnostics) but HTTP
// handlers never echo it. Delivery failures are wrapped in ErrResetDelivery so
// the HTTP layer can keep its account-enumeration-safe 202 response.
func (s *Service) StartPasswordReset(ctx context.Context, email string) (string, error) {
	var userID, recipient string
	err := s.db.QueryRow(ctx, `SELECT id::text,email FROM identity.users WHERE email_normalized=$1 AND status='active'`, strings.ToLower(strings.TrimSpace(email))).Scan(&userID, &recipient)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	token, err := RandomToken(48)
	if err != nil {
		return "", err
	}
	_, err = s.db.Exec(ctx, `INSERT INTO identity.password_resets(user_id,token_hash,expires_at) VALUES($1::uuid,$2,now()+interval '20 minutes')`, userID, TokenHash(s.cfg.TokenPepper, token))
	if err != nil {
		return "", err
	}
	if s.resetNotifier != nil {
		if err := s.resetNotifier.NotifyPasswordReset(ctx, recipient, token); err != nil {
			return "", fmt.Errorf("%w: %v", ErrResetDelivery, err)
		}
	}
	return token, nil
}

func (s *Service) CompletePasswordReset(ctx context.Context, raw, password string) error {
	hash, err := HashPassword(password)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var resetID, userID string
	var consumed *time.Time
	var expires time.Time
	err = tx.QueryRow(ctx, `SELECT id::text,user_id::text,consumed_at,expires_at FROM identity.password_resets WHERE token_hash=$1 FOR UPDATE`, TokenHash(s.cfg.TokenPepper, raw)).Scan(&resetID, &userID, &consumed, &expires)
	if err != nil || consumed != nil || expires.Before(time.Now()) {
		return ErrInvalidToken
	}
	// Consume the presented token and invalidate every other outstanding reset
	// token for this user so older reset links cannot be replayed afterwards.
	_, err = tx.Exec(ctx, `UPDATE identity.password_resets SET consumed_at=now() WHERE id=$1::uuid OR (user_id=$2::uuid AND consumed_at IS NULL)`, resetID, userID)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE identity.users SET password_hash=$2,password_changed_at=now(),failed_login_count=0,locked_until=NULL,version=version+1,updated_at=now() WHERE id=$1::uuid`, userID, hash)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE identity.sessions SET revoked_at=now(),revoke_reason='password_reset' WHERE user_id=$1::uuid AND revoked_at IS NULL`, userID)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE identity.refresh_tokens rt SET revoked_at=now() FROM identity.sessions se WHERE rt.session_id=se.id AND se.user_id=$1::uuid`, userID)
	if err != nil {
		return err
	}
	if err = audit(ctx, tx, userID, "identity.password.reset", "user", userID, "", nil); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Service) EnrollMFA(ctx context.Context, p Principal) (string, error) {
	var enabled bool
	if err := s.db.QueryRow(ctx, `SELECT mfa_enabled FROM identity.users WHERE id=$1::uuid AND status='active'`, p.UserID).Scan(&enabled); err != nil {
		return "", err
	}
	if enabled {
		return "", ErrConflict
	}
	secret, err := NewTOTPSecret()
	if err != nil {
		return "", err
	}
	encrypted, err := EncryptSecret(s.cfg.MFAEncryptionKey, secret)
	if err != nil {
		return "", err
	}
	_, err = s.db.Exec(ctx, `INSERT INTO identity.mfa_secrets(user_id,secret_ciphertext,enabled_at,last_used_step) VALUES($1::uuid,$2,NULL,0) ON CONFLICT(user_id) DO UPDATE SET secret_ciphertext=excluded.secret_ciphertext,enabled_at=NULL,last_used_step=0`, p.UserID, encrypted)
	if err != nil {
		return "", err
	}
	return secret, nil
}

func (s *Service) ConfirmMFA(ctx context.Context, p Principal, code string) error {
	var encrypted []byte
	var step int64
	err := s.db.QueryRow(ctx, `SELECT secret_ciphertext,last_used_step FROM identity.mfa_secrets WHERE user_id=$1::uuid AND enabled_at IS NULL`, p.UserID).Scan(&encrypted, &step)
	if err != nil {
		return ErrMFARequired
	}
	secret, err := DecryptSecret(s.cfg.MFAEncryptionKey, encrypted)
	if err != nil {
		return err
	}
	accepted, ok := VerifyTOTP(secret, code, time.Now(), step)
	if !ok {
		return ErrMFARequired
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	result, err := tx.Exec(ctx, `UPDATE identity.mfa_secrets SET enabled_at=now(),last_used_step=$2 WHERE user_id=$1::uuid AND enabled_at IS NULL AND last_used_step<$2`, p.UserID, accepted)
	if err != nil {
		return err
	}
	if result.RowsAffected() != 1 {
		return ErrMFARequired
	}
	_, err = tx.Exec(ctx, `UPDATE identity.users SET mfa_enabled=true WHERE id=$1::uuid`, p.UserID)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Service) verifyMFA(ctx context.Context, userID, code string) error {
	var encrypted []byte
	var last int64
	err := s.db.QueryRow(ctx, `SELECT secret_ciphertext,last_used_step FROM identity.mfa_secrets WHERE user_id=$1::uuid AND enabled_at IS NOT NULL`, userID).Scan(&encrypted, &last)
	if err != nil {
		return ErrMFARequired
	}
	secret, err := DecryptSecret(s.cfg.MFAEncryptionKey, encrypted)
	if err != nil {
		return err
	}
	step, ok := VerifyTOTP(secret, code, time.Now(), last)
	if !ok {
		return ErrMFARequired
	}
	res, err := s.db.Exec(ctx, `UPDATE identity.mfa_secrets SET last_used_step=$2 WHERE user_id=$1::uuid AND last_used_step<$2`, userID, step)
	if err != nil || res.RowsAffected() != 1 {
		return ErrMFARequired
	}
	return nil
}

func (s *Service) StartOIDCChallenge(ctx context.Context) (string, error) {
	nonce, err := RandomToken(32)
	if err != nil {
		return "", err
	}
	_, err = s.db.Exec(ctx, `INSERT INTO identity.oidc_challenges(nonce_hash,expires_at) VALUES($1,now()+interval '5 minutes')`, TokenHash(s.cfg.TokenPepper, nonce))
	return nonce, err
}

func (s *Service) OIDCLoginWithNonce(ctx context.Context, raw, nonce, deviceLabel, fingerprint, ip, userAgent string) (TokenPair, error) {
	if s.cfg.OIDCIssuer == "" || s.cfg.Audience == "" {
		return TokenPair{}, ErrInvalidToken
	}
	provider, err := oidc.NewProvider(ctx, s.cfg.OIDCIssuer)
	if err != nil {
		return TokenPair{}, err
	}
	verifier := provider.Verifier(&oidc.Config{ClientID: s.cfg.Audience})
	idToken, err := verifier.Verify(ctx, raw)
	if err != nil {
		return TokenPair{}, ErrInvalidToken
	}
	var claims struct {
		Email         string `json:"email"`
		EmailVerified bool   `json:"email_verified"`
	}
	if err = idToken.Claims(&claims); err != nil || !claims.EmailVerified || claims.Email == "" || nonce == "" || idToken.Nonce != nonce {
		return TokenPair{}, ErrInvalidToken
	}
	challenge, err := s.db.Exec(ctx, `UPDATE identity.oidc_challenges SET consumed_at=now() WHERE nonce_hash=$1 AND consumed_at IS NULL AND expires_at>now()`, TokenHash(s.cfg.TokenPepper, nonce))
	if err != nil || challenge.RowsAffected() != 1 {
		return TokenPair{}, ErrInvalidToken
	}
	var userID, tenantID string
	err = s.db.QueryRow(ctx, `SELECT u.id::text,coalesce(u.tenant_id::text,'') FROM identity.oidc_identities o JOIN identity.users u ON u.id=o.user_id WHERE o.issuer=$1 AND o.subject=$2 AND u.status='active'`, idToken.Issuer, idToken.Subject).Scan(&userID, &tenantID)
	if errors.Is(err, pgx.ErrNoRows) {
		tx, txErr := s.db.Begin(ctx)
		if txErr != nil {
			return TokenPair{}, txErr
		}
		defer tx.Rollback(ctx)
		txErr = tx.QueryRow(ctx, `INSERT INTO identity.users(email,password_hash,status) VALUES($1,NULL,'active') RETURNING id::text`, strings.ToLower(claims.Email)).Scan(&userID)
		if txErr != nil {
			return TokenPair{}, txErr
		}
		_, txErr = tx.Exec(ctx, `INSERT INTO identity.user_roles(user_id,role_id) SELECT $1::uuid,id FROM identity.roles WHERE code='CUSTOMER'`, userID)
		if txErr != nil {
			return TokenPair{}, txErr
		}
		_, txErr = tx.Exec(ctx, `INSERT INTO identity.oidc_identities(issuer,subject,user_id,email_verified) VALUES($1,$2,$3::uuid,true)`, idToken.Issuer, idToken.Subject, userID)
		if txErr != nil {
			return TokenPair{}, txErr
		}
		if txErr = tx.Commit(ctx); txErr != nil {
			return TokenPair{}, txErr
		}
	} else if err == nil {
		_, err = s.db.Exec(ctx, `UPDATE identity.oidc_identities SET email_verified=true WHERE issuer=$1 AND subject=$2`, idToken.Issuer, idToken.Subject)
	}
	if err != nil {
		return TokenPair{}, err
	}
	return s.issueSession(ctx, userID, tenantID, deviceLabel, fingerprint, ip, userAgent)
}

// AssignRole records privileged changes as pending maker-checker requests.
func (s *Service) AssignRole(ctx context.Context, p Principal, userID, roleCode, tenantID string) (string, error) {
	if roleCode == "SUPER_ADMIN" && (tenantID != "" || p.TenantID != "") {
		return "", ErrForbidden
	}
	if ok, err := s.HasPermission(ctx, p, "identity.roles.assign", "", "", tenantID); err != nil || !ok {
		return "", ErrForbidden
	}
	if userID == p.UserID {
		return "", ErrForbidden
	}
	var exists bool
	err := s.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM identity.users WHERE id=$1::uuid AND tenant_id IS NOT DISTINCT FROM nullif($2,'')::uuid) AND EXISTS(SELECT 1 FROM identity.roles WHERE code=$3)`, userID, tenantID, roleCode).Scan(&exists)
	if err != nil || !exists {
		return "", ErrConflict
	}
	payload, _ := json.Marshal(map[string]string{"userId": userID, "roleCode": roleCode})
	var id string
	err = s.db.QueryRow(ctx, `INSERT INTO administration.approvals(tenant_id,operation,payload,maker_user_id) VALUES(nullif($1,'')::uuid,'identity.role.assign',$2::jsonb,$3::uuid) RETURNING id::text`, tenantID, string(payload), p.UserID).Scan(&id)
	if err != nil {
		return "", err
	}
	return id, nil
}

type Permission struct {
	Code         string `json:"code"`
	Description  string `json:"description"`
	ResourceType string `json:"resourceType"`
	Action       string `json:"action"`
}

func (s *Service) Permissions(ctx context.Context, p Principal) ([]Permission, error) {
	allowed, err := s.HasPermission(ctx, p, "identity.permissions.manage", "", "", p.TenantID)
	if err != nil || !allowed {
		return nil, ErrForbidden
	}
	rows, err := s.db.Query(ctx, `SELECT code,description,resource_type,action FROM identity.permissions ORDER BY code`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]Permission, 0)
	for rows.Next() {
		var item Permission
		if err = rows.Scan(&item.Code, &item.Description, &item.ResourceType, &item.Action); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}
func (s *Service) GrantPermission(ctx context.Context, p Principal, roleCode, permissionCode, tenantID string) (string, error) {
	// role_permissions is a global catalog. Tenant-scoped administrators must
	// never be able to mutate a mapping that would affect other tenants.
	if tenantID != "" || p.TenantID != "" {
		return "", ErrForbidden
	}
	allowed, err := s.HasPermission(ctx, p, "identity.permissions.manage", "", "", tenantID)
	if err != nil || !allowed {
		return "", ErrForbidden
	}
	var exists bool
	err = s.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM identity.roles WHERE code=$1) AND EXISTS(SELECT 1 FROM identity.permissions WHERE code=$2)`, roleCode, permissionCode).Scan(&exists)
	if err != nil || !exists {
		return "", ErrConflict
	}
	payload, _ := json.Marshal(map[string]string{"roleCode": roleCode, "permissionCode": permissionCode})
	var id string
	err = s.db.QueryRow(ctx, `INSERT INTO administration.approvals(tenant_id,operation,payload,maker_user_id) VALUES(nullif($1,'')::uuid,'identity.permission.grant',$2::jsonb,$3::uuid) RETURNING id::text`, tenantID, string(payload), p.UserID).Scan(&id)
	return id, err
}

func (s *Service) DecideApproval(ctx context.Context, p Principal, approvalID string, approve bool) error {
	var maker, tenant, operation, payload string
	var status string
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	err = tx.QueryRow(ctx, `SELECT maker_user_id::text,coalesce(tenant_id::text,''),operation,payload::text,status FROM administration.approvals WHERE id=$1::uuid FOR UPDATE`, approvalID).Scan(&maker, &tenant, &operation, &payload, &status)
	if err != nil {
		return ErrInvalidToken
	}
	if maker == p.UserID || status != "pending" {
		return ErrForbidden
	}
	requiredPermission := "identity.roles.assign"
	if operation == "identity.permission.grant" {
		requiredPermission = "identity.permissions.manage"
	}
	allowed, err := s.HasPermission(ctx, p, requiredPermission, "", "", tenant)
	if err != nil || !allowed {
		return ErrForbidden
	}
	decision := "rejected"
	if approve {
		decision = "approved"
	}
	if approve && operation == "identity.role.assign" {
		var body struct {
			UserID   string `json:"userId"`
			RoleCode string `json:"roleCode"`
		}
		if json.Unmarshal([]byte(payload), &body) != nil {
			return ErrConflict
		}
		_, err = tx.Exec(ctx, `INSERT INTO identity.user_roles(user_id,role_id,tenant_id,granted_by) SELECT $1::uuid,r.id,nullif($2,'')::uuid,$3::uuid FROM identity.roles r WHERE r.code=$4 ON CONFLICT DO NOTHING`, body.UserID, tenant, p.UserID, body.RoleCode)
		if err != nil {
			return err
		}
	}
	if approve && operation == "identity.permission.grant" {
		var body struct {
			RoleCode       string `json:"roleCode"`
			PermissionCode string `json:"permissionCode"`
		}
		if json.Unmarshal([]byte(payload), &body) != nil {
			return ErrConflict
		}
		_, err = tx.Exec(ctx, `INSERT INTO identity.role_permissions(role_id,permission_id) SELECT r.id,p.id FROM identity.roles r CROSS JOIN identity.permissions p WHERE r.code=$1 AND p.code=$2 ON CONFLICT DO NOTHING`, body.RoleCode, body.PermissionCode)
		if err != nil {
			return err
		}
	}
	_, err = tx.Exec(ctx, `UPDATE administration.approvals SET status=$2,checker_user_id=$3::uuid,decided_at=now() WHERE id=$1::uuid`, approvalID, decision, p.UserID)
	if err != nil {
		return err
	}
	if err = audit(ctx, tx, p.UserID, "administration.approval."+decision, "approval", approvalID, "", nil); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func audit(ctx context.Context, tx pgx.Tx, actor, event, resource, id, requestID string, metadata any) error {
	data, _ := json.Marshal(metadata)
	if metadata == nil {
		data = []byte(`{}`)
	}
	_, err := tx.Exec(ctx, `INSERT INTO audit.events(actor_user_id,event_type,resource_type,resource_id,request_id,metadata) VALUES(nullif($1,'')::uuid,$2,$3,nullif($4,''),nullif($5,''),$6::jsonb)`, actor, event, resource, id, requestID, string(data))
	return err
}
func (s *Service) auditStandalone(ctx context.Context, actor, event, resource, id, tenantID string, metadata any) error {
	data, _ := json.Marshal(metadata)
	if metadata == nil {
		data = []byte(`{}`)
	}
	_, err := s.db.Exec(ctx, `INSERT INTO audit.events(actor_user_id,tenant_id,event_type,resource_type,resource_id,metadata) VALUES(nullif($1,'')::uuid,nullif($2,'')::uuid,$3,$4,nullif($5,''),$6::jsonb)`, actor, tenantID, event, resource, id, string(data))
	return err
}
func tenantValue(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}

// ConstantTimeEqual is used for security-sensitive fixed-size comparison tests.
func ConstantTimeEqual(a, b []byte) bool {
	return len(a) == len(b) && subtle.ConstantTimeCompare(a, b) == 1
}
