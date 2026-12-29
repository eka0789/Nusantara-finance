package customer

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/nusantara-finance/nusantara-finance/internal/identity"
	"golang.org/x/crypto/argon2"
)

var ErrForbidden = errors.New("forbidden")
var ErrConflict = errors.New("invalid customer or KYC transition")

type Principal = identity.Principal

// Authorizer is the identity permission check, injected to avoid trusting
// roles or permissions supplied by the client.
type Authorizer interface {
	HasPermission(ctx context.Context, p Principal, permission, resourceID, ownerID, tenantID string) (bool, error)
}

// Provider abstracts an external identity-verification provider.
// MockProvider is for local testing only; production injects a real adapter.
type Provider interface {
	Check(context.Context, string, string) (ProviderResult, error)
}

type ProviderResult struct {
	Reference string
	Risk      string
	Decision  string
	Reason    string
}

// MockProvider: identity numbers ending 9999 auto-approve, ending 0000
// auto-reject, everything else goes to manual review. Local testing only.
type MockProvider struct{}

func (MockProvider) Check(_ context.Context, identityNumber, _ string) (ProviderResult, error) {
	decision := "review"
	if strings.HasSuffix(identityNumber, "0000") {
		decision = "reject"
	}
	if strings.HasSuffix(identityNumber, "9999") {
		decision = "approve"
	}
	return ProviderResult{Reference: "mock-" + uuid.NewString(), Risk: "medium", Decision: decision, Reason: "mock local provider result"}, nil
}

type Service struct {
	db       *pgxpool.Pool
	auth     Authorizer
	piiKey   string
	store    PrivateStore
	provider Provider
	maxBytes int64
	urlTTL   time.Duration
}

func NewService(db *pgxpool.Pool, auth Authorizer, key string, store PrivateStore, provider Provider, max int64, ttl time.Duration) (*Service, error) {
	if db == nil || len(key) < 32 || store == nil || provider == nil || max < 1 || ttl <= 0 {
		return nil, errors.New("invalid customer service dependencies")
	}
	return &Service{db: db, auth: auth, piiKey: key, store: store, provider: provider, maxBytes: max, urlTTL: ttl}, nil
}

type Profile struct {
	UserID         string `json:"userId"`
	FullName       string `json:"fullName"`
	DateOfBirth    string `json:"dateOfBirth"`
	IdentityMasked string `json:"identityNumberMasked"`
	Risk           string `json:"riskClassification"`
	KYCStatus      string `json:"kycStatus"`
	CaseID         string `json:"kycCaseId,omitempty"`
}

type Consent struct {
	Purpose string `json:"purpose"`
	Version string `json:"version"`
	Granted bool   `json:"granted"`
}

type QueueItem struct {
	CaseID    string `json:"caseId"`
	UserID    string `json:"userId"`
	Status    string `json:"status"`
	CreatedAt string `json:"createdAt"`
}

// CreateProfile stores encrypted PII and opens a DRAFT KYC case so documents
// can be uploaded before submission.
func (s *Service) CreateProfile(ctx context.Context, p Principal, name, dob, identityNumber string) (Profile, error) {
	if p.UserID == "" || len(name) < 2 || len(name) > 160 || len(dob) != 10 || len(identityNumber) < 8 || len(identityNumber) > 32 {
		return Profile{}, ErrConflict
	}
	n, err := enc(s.piiKey, name)
	if err != nil {
		return Profile{}, err
	}
	d, err := enc(s.piiKey, dob)
	if err != nil {
		return Profile{}, err
	}
	c, err := enc(s.piiKey, identityNumber)
	if err != nil {
		return Profile{}, err
	}
	// Deterministic keyed hash for uniqueness checks; plaintext is never stored.
	h := argon2.IDKey([]byte(identityNumber), []byte(s.piiKey), 1, 32*1024, 1, 32)
	last4 := identityNumber[len(identityNumber)-4:]

	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Profile{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	var out Profile
	err = tx.QueryRow(ctx, `INSERT INTO customers.profiles(user_id,tenant_id,full_name_ciphertext,date_of_birth_ciphertext,identity_number_ciphertext,identity_number_hash,identity_number_last4)
		VALUES($1::uuid,nullif($2,'')::uuid,$3,$4,$5,$6,$7) RETURNING user_id::text,risk_classification,kyc_status`,
		p.UserID, p.TenantID, n, d, c, h, last4).Scan(&out.UserID, &out.Risk, &out.KYCStatus)
	if err != nil {
		return Profile{}, err
	}
	err = tx.QueryRow(ctx, `INSERT INTO customers.kyc_cases(user_id,tenant_id,status) VALUES($1::uuid,nullif($2,'')::uuid,'DRAFT') RETURNING id::text`,
		p.UserID, p.TenantID).Scan(&out.CaseID)
	if err != nil {
		return Profile{}, err
	}
	if err := s.history(ctx, tx, out.CaseID, p.UserID, p.UserID, "", "DRAFT", "profile created", nil); err != nil {
		return Profile{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Profile{}, err
	}
	out.FullName = name
	out.DateOfBirth = dob
	out.IdentityMasked = "********" + last4
	_ = s.audit(ctx, p, out.UserID, "profile.created", nil)
	return out, nil
}

// Profile returns a profile to its owner, or to a principal holding
// customer.profile.read for that tenant (for example a KYC analyst).
func (s *Service) Profile(ctx context.Context, p Principal, userID string) (Profile, error) {
	var out Profile
	var n, d []byte
	var last, tenantID string
	err := s.db.QueryRow(ctx, `SELECT user_id::text,coalesce(tenant_id::text,''),full_name_ciphertext,date_of_birth_ciphertext,identity_number_last4,risk_classification,kyc_status
		FROM customers.profiles WHERE user_id=$1::uuid`, userID).Scan(&out.UserID, &tenantID, &n, &d, &last, &out.Risk, &out.KYCStatus)
	if err != nil {
		return Profile{}, err
	}
	if userID != p.UserID {
		if s.auth == nil {
			return Profile{}, ErrForbidden
		}
		ok, err := s.auth.HasPermission(ctx, p, "customer.profile.read", userID, userID, tenantID)
		if err != nil {
			return Profile{}, err
		}
		if !ok {
			return Profile{}, ErrForbidden
		}
	} else if tenantID != p.TenantID {
		return Profile{}, ErrForbidden
	}
	out.FullName, err = dec(s.piiKey, n)
	if err != nil {
		return Profile{}, err
	}
	out.DateOfBirth, err = dec(s.piiKey, d)
	if err != nil {
		return Profile{}, err
	}
	out.IdentityMasked = "********" + strings.TrimSpace(last)
	return out, nil
}

func (s *Service) AddAddress(ctx context.Context, p Principal, label, address string) (string, error) {
	if len(label) < 1 || len(label) > 60 || len(address) < 8 || len(address) > 1000 {
		return "", ErrConflict
	}
	v, err := enc(s.piiKey, address)
	if err != nil {
		return "", err
	}
	var id string
	err = s.db.QueryRow(ctx, `INSERT INTO customers.addresses(user_id,tenant_id,label,address_ciphertext)
		SELECT user_id,tenant_id,$3,$4 FROM customers.profiles
		WHERE user_id=$1::uuid AND tenant_id IS NOT DISTINCT FROM nullif($2,'')::uuid RETURNING id::text`,
		p.UserID, p.TenantID, label, v).Scan(&id)
	if err == nil {
		_ = s.audit(ctx, p, id, "address.created", nil)
	}
	return id, err
}

// RecordConsent stores a consent decision; the client IP is hashed, never kept raw.
func (s *Service) RecordConsent(ctx context.Context, p Principal, purpose, version string, granted bool, clientIP string) error {
	if len(purpose) < 1 || len(purpose) > 100 || len(version) < 1 || len(version) > 32 {
		return ErrConflict
	}
	ipHash := sha256.Sum256([]byte(clientIP))
	res, err := s.db.Exec(ctx, `INSERT INTO customers.consents(user_id,tenant_id,purpose,version,granted,ip_hash)
		SELECT user_id,tenant_id,$3,$4,$5,$6 FROM customers.profiles
		WHERE user_id=$1::uuid AND tenant_id IS NOT DISTINCT FROM nullif($2,'')::uuid
		ON CONFLICT(user_id,purpose,version) DO UPDATE SET granted=EXCLUDED.granted, recorded_at=now(), ip_hash=EXCLUDED.ip_hash`,
		p.UserID, p.TenantID, purpose, version, granted, ipHash[:])
	if err != nil {
		return err
	}
	if res.RowsAffected() == 0 {
		return ErrForbidden
	}
	_ = s.audit(ctx, p, p.UserID, "consent.recorded", map[string]any{"purpose": purpose, "version": version, "granted": granted})
	return nil
}

// Submit moves the customer's DRAFT (or NEEDS_CORRECTION) case to SUBMITTED.
func (s *Service) Submit(ctx context.Context, p Principal) (string, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	var id, newStatus string
	err = tx.QueryRow(ctx, `UPDATE customers.kyc_cases SET status='SUBMITTED',submitted_at=now(),updated_at=now()
		WHERE user_id=$1::uuid AND tenant_id IS NOT DISTINCT FROM nullif($2,'')::uuid AND status IN ('DRAFT','NEEDS_CORRECTION')
		RETURNING id::text,status`, p.UserID, p.TenantID).Scan(&id, &newStatus)
	if err != nil {
		return "", ErrConflict
	}
	// From-status for history: the latest history row still holds the
	// pre-submit status (DRAFT or NEEDS_CORRECTION) inside this transaction.
	var from string
	_ = tx.QueryRow(ctx, `SELECT to_status FROM customers.kyc_history WHERE case_id=$1::uuid ORDER BY id DESC LIMIT 1`, id).Scan(&from)
	if from == "" {
		from = "DRAFT"
	}
	_, err = tx.Exec(ctx, `UPDATE customers.profiles SET kyc_status='SUBMITTED',version=version+1,updated_at=now()
		WHERE user_id=$1::uuid AND tenant_id IS NOT DISTINCT FROM nullif($2,'')::uuid`, p.UserID, p.TenantID)
	if err != nil {
		return "", err
	}
	if err := s.history(ctx, tx, id, p.UserID, p.UserID, from, "SUBMITTED", "customer submission", nil); err != nil {
		return "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	_ = s.audit(ctx, p, id, "kyc.submitted", nil)
	return id, nil
}

var validKinds = map[string]bool{
	"identity_front": true, "identity_back": true, "selfie": true, "address_proof": true, "other": true,
}

// Upload stores a document in private storage after type, size, content and
// malware-marker checks. Returns the document ID and a short-lived signed URL.
func (s *Service) Upload(ctx context.Context, p Principal, caseID, kind, contentType string, body io.Reader, size int64) (string, string, error) {
	if !validKinds[kind] {
		return "", "", ErrInvalidDocument
	}
	if err := validateDocument(contentType, size, s.maxBytes); err != nil {
		return "", "", err
	}
	var owner string
	err := s.db.QueryRow(ctx, `SELECT user_id::text FROM customers.kyc_cases
		WHERE id=$1::uuid AND tenant_id IS NOT DISTINCT FROM nullif($2,'')::uuid AND status IN ('DRAFT','NEEDS_CORRECTION')`,
		caseID, p.TenantID).Scan(&owner)
	if err != nil || owner != p.UserID {
		return "", "", ErrForbidden
	}
	data, err := io.ReadAll(io.LimitReader(body, s.maxBytes+1))
	if err != nil || int64(len(data)) != size || int64(len(data)) > s.maxBytes {
		return "", "", ErrInvalidDocument
	}
	if httpDetect(data) != contentType {
		return "", "", ErrInvalidDocument
	}
	if bytes.Contains(data, []byte("EICAR-STANDARD-ANTIVIRUS-TEST-FILE")) {
		return "", "", ErrInvalidDocument
	}
	key, err := randomObjectKey()
	if err != nil {
		return "", "", err
	}
	if err := s.store.Put(key, bytes.NewReader(data)); err != nil {
		return "", "", err
	}
	sum := sha256.Sum256(data)
	var docID string
	err = s.db.QueryRow(ctx, `INSERT INTO customers.documents(case_id,user_id,tenant_id,kind,object_key,content_type,size_bytes,sha256,scan_status,scanned_at)
		VALUES($1::uuid,$2::uuid,nullif($3,'')::uuid,$4,$5,$6,$7,$8,'clean',now()) RETURNING id::text`,
		caseID, p.UserID, p.TenantID, kind, key, contentType, size, sum[:]).Scan(&docID)
	if err != nil {
		return "", "", err
	}
	exp := time.Now().Add(s.urlTTL)
	sig := s.store.Sign("download", key, exp)
	_ = s.audit(ctx, p, caseID, "document.uploaded", map[string]any{"documentId": docID, "kind": kind, "sha256": hex.EncodeToString(sum[:])})
	return docID, objectURL("", docID, sig, exp), nil
}

// Queue lists cases awaiting review for principals holding kyc.review.
func (s *Service) Queue(ctx context.Context, p Principal) ([]QueueItem, error) {
	if s.auth == nil {
		return nil, ErrForbidden
	}
	ok, err := s.auth.HasPermission(ctx, p, "kyc.review", "", "", p.TenantID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrForbidden
	}
	rows, err := s.db.Query(ctx, `SELECT id::text,user_id::text,status,created_at::text FROM customers.kyc_cases
		WHERE tenant_id IS NOT DISTINCT FROM nullif($1,'')::uuid AND status IN ('SUBMITTED','UNDER_REVIEW')
		ORDER BY created_at ASC LIMIT 100`, p.TenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []QueueItem{}
	for rows.Next() {
		var it QueueItem
		if err := rows.Scan(&it.CaseID, &it.UserID, &it.Status, &it.CreatedAt); err != nil {
			return nil, err
		}
		items = append(items, it)
	}
	return items, rows.Err()
}

// Review applies a manual/provider decision. The identity number is decrypted
// in-process (never in SQL) and only passed to the verification provider.
func (s *Service) Review(ctx context.Context, p Principal, caseID, action, reason string) (string, error) {
	actions := map[string]string{"start_review": "UNDER_REVIEW", "needs_correction": "NEEDS_CORRECTION", "approve": "APPROVED", "reject": "REJECTED"}
	next, valid := actions[action]
	if !valid {
		return "", ErrConflict
	}
	// Permission first, using trusted tenant/owner data read from the case.
	var ownerTenant string
	err := s.db.QueryRow(ctx, `SELECT coalesce(tenant_id::text,'') FROM customers.kyc_cases WHERE id=$1::uuid`, caseID).Scan(&ownerTenant)
	if err != nil {
		return "", ErrForbidden
	}
	if s.auth == nil {
		return "", ErrForbidden
	}
	ok, err := s.auth.HasPermission(ctx, p, "kyc.review", caseID, "", ownerTenant)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", ErrForbidden
	}

	tx, err := s.db.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	var uid, old string
	var ciphertext []byte
	err = tx.QueryRow(ctx, `SELECT c.user_id::text,c.status,pr.identity_number_ciphertext
		FROM customers.kyc_cases c JOIN customers.profiles pr ON pr.user_id=c.user_id
		WHERE c.id=$1::uuid AND c.tenant_id IS NOT DISTINCT FROM nullif($2,'')::uuid FOR UPDATE OF c`,
		caseID, ownerTenant).Scan(&uid, &old, &ciphertext)
	if err != nil {
		return "", ErrForbidden
	}
	if !transition(old, next) {
		return "", ErrConflict
	}
	number, err := dec(s.piiKey, ciphertext)
	if err != nil {
		return "", err
	}
	res, err := s.provider.Check(ctx, number, caseID)
	if err != nil {
		return "", err
	}
	if action == "approve" && res.Decision == "reject" {
		return "", ErrConflict
	}
	if action == "reject" && res.Decision == "approve" {
		return "", ErrConflict
	}
	risk := res.Risk
	if risk != "low" && risk != "medium" && risk != "high" && risk != "prohibited" {
		risk = "medium"
	}
	_, err = tx.Exec(ctx, `UPDATE customers.kyc_cases SET status=$2,reviewer_user_id=$3::uuid,review_reason=$4,provider_reference=$5,
		decided_at=CASE WHEN $2 IN ('APPROVED','REJECTED') THEN now() ELSE decided_at END,updated_at=now() WHERE id=$1::uuid`,
		caseID, next, p.UserID, reason, res.Reference)
	if err != nil {
		return "", err
	}
	_, err = tx.Exec(ctx, `UPDATE customers.profiles SET kyc_status=$2,risk_classification=$3,updated_at=now() WHERE user_id=$1::uuid`,
		uid, next, risk)
	if err != nil {
		return "", err
	}
	if err := s.history(ctx, tx, caseID, uid, p.UserID, old, next, reason, map[string]any{"provider": res.Reference}); err != nil {
		return "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	_ = s.audit(ctx, p, caseID, "kyc.review."+next, nil)
	return next, nil
}

// Expire moves an APPROVED case to EXPIRED (requires kyc.review).
func (s *Service) Expire(ctx context.Context, p Principal, caseID string) (string, error) {
	var tenantID string
	err := s.db.QueryRow(ctx, `SELECT coalesce(tenant_id::text,'') FROM customers.kyc_cases WHERE id=$1::uuid`, caseID).Scan(&tenantID)
	if err != nil || s.auth == nil {
		return "", ErrForbidden
	}
	ok, err := s.auth.HasPermission(ctx, p, "kyc.review", caseID, "", tenantID)
	if err != nil || !ok {
		return "", ErrForbidden
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	var uid, old string
	err = tx.QueryRow(ctx, `SELECT user_id::text,status FROM customers.kyc_cases WHERE id=$1::uuid FOR UPDATE`, caseID).Scan(&uid, &old)
	if err != nil {
		return "", ErrForbidden
	}
	if !transition(old, "EXPIRED") {
		return "", ErrConflict
	}
	if _, err := tx.Exec(ctx, `UPDATE customers.kyc_cases SET status='EXPIRED',updated_at=now() WHERE id=$1::uuid`, caseID); err != nil {
		return "", err
	}
	if _, err := tx.Exec(ctx, `UPDATE customers.profiles SET kyc_status='EXPIRED',updated_at=now() WHERE user_id=$1::uuid`, uid); err != nil {
		return "", err
	}
	if err := s.history(ctx, tx, caseID, uid, p.UserID, old, "EXPIRED", "expired", nil); err != nil {
		return "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	_ = s.audit(ctx, p, caseID, "kyc.review.EXPIRED", nil)
	return "EXPIRED", nil
}

// Download opens a document for its owner, or a principal holding
// kyc.document.read, when the signed URL is valid and unexpired.
func (s *Service) Download(ctx context.Context, p Principal, docID string, expires int64, sig string) (io.ReadCloser, error) {
	var key, owner, tenantID string
	err := s.db.QueryRow(ctx, `SELECT object_key,user_id::text,coalesce(tenant_id::text,'') FROM customers.documents
		WHERE id=$1::uuid AND scan_status='clean'`, docID).Scan(&key, &owner, &tenantID)
	if err != nil {
		return nil, ErrForbidden
	}
	if tenantID != p.TenantID && owner != p.UserID {
		return nil, ErrForbidden
	}
	if owner != p.UserID {
		if s.auth == nil {
			return nil, ErrForbidden
		}
		ok, err := s.auth.HasPermission(ctx, p, "kyc.document.read", docID, owner, tenantID)
		if err != nil || !ok {
			return nil, ErrForbidden
		}
	}
	if time.Now().Unix() > expires || !s.store.Verify("download", key, sig, time.Unix(expires, 0)) {
		return nil, ErrForbidden
	}
	_ = s.audit(ctx, p, docID, "document.downloaded", nil)
	return s.store.Open(key)
}

func (s *Service) history(ctx context.Context, tx pgx.Tx, id, uid, actor, from, to, reason string, meta any) error {
	b, _ := json.Marshal(meta)
	if from == "" {
		_, err := tx.Exec(ctx, `INSERT INTO customers.kyc_history(case_id,user_id,tenant_id,actor_user_id,from_status,to_status,reason,metadata)
			SELECT $1::uuid,$2::uuid,tenant_id,$3::uuid,NULL,$4,$5,$6::jsonb FROM customers.profiles WHERE user_id=$2::uuid`,
			id, uid, actor, to, reason, string(b))
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO customers.kyc_history(case_id,user_id,tenant_id,actor_user_id,from_status,to_status,reason,metadata)
		SELECT $1::uuid,$2::uuid,tenant_id,$3::uuid,$4,$5,$6,$7::jsonb FROM customers.profiles WHERE user_id=$2::uuid`,
		id, uid, actor, from, to, reason, string(b))
	return err
}

func (s *Service) audit(ctx context.Context, p Principal, resource, event string, meta any) error {
	b, _ := json.Marshal(meta)
	_, err := s.db.Exec(ctx, `INSERT INTO audit.events(actor_user_id,tenant_id,event_type,resource_type,resource_id,metadata)
		VALUES($1::uuid,nullif($2,'')::uuid,$3,'customer',$4,$5::jsonb)`,
		p.UserID, p.TenantID, "customer."+event, resource, string(b))
	return err
}

// transition mirrors the database guard in migration 000003.
func transition(a, b string) bool {
	switch a {
	case "DRAFT":
		return b == "SUBMITTED"
	case "SUBMITTED":
		return b == "UNDER_REVIEW" || b == "NEEDS_CORRECTION" || b == "REJECTED"
	case "UNDER_REVIEW":
		return b == "APPROVED" || b == "REJECTED" || b == "NEEDS_CORRECTION"
	case "NEEDS_CORRECTION":
		return b == "SUBMITTED" || b == "REJECTED"
	case "APPROVED":
		return b == "EXPIRED"
	}
	return false
}

func enc(k, v string) ([]byte, error) { return identity.EncryptSecret(k, v) }
func dec(k string, v []byte) (string, error) {
	return identity.DecryptSecret(k, v)
}

func signed(key []byte, op, obj string, expires time.Time) string {
	m := hmac.New(sha256.New, key)
	fmt.Fprintf(m, "%s\n%s\n%d", op, obj, expires.Unix())
	return hex.EncodeToString(m.Sum(nil))
}

// verifySigned recomputes the signature over the same expiry used at signing
// time and compares in constant time. Expiry itself is checked by the caller.
func verifySigned(key []byte, op, obj, sig string, expires time.Time) bool {
	if len(sig) != 64 {
		return false
	}
	expected := signed(key, op, obj, expires)
	return subtle.ConstantTimeCompare([]byte(sig), []byte(expected)) == 1
}

func httpDetect(b []byte) string {
	if len(b) >= 5 && string(b[:5]) == "%PDF-" {
		return "application/pdf"
	}
	if len(b) >= 8 && hex.EncodeToString(b[:8]) == "89504e470d0a1a0a" {
		return "image/png"
	}
	if len(b) >= 3 && hex.EncodeToString(b[:3]) == "ffd8ff" {
		return "image/jpeg"
	}
	return ""
}
