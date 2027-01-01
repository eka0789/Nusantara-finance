package hasura

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"sort"
	"strings"

	"github.com/gin-gonic/gin"
)

func jsonUnmarshal(data []byte, dst any) error { return json.Unmarshal(data, dst) }

// rolePriority is ordered from least to most privileged. The first role the
// user holds becomes x-hasura-default-role so that a multi-role principal does
// not silently receive elevated permissions when no x-hasura-role header is
// sent. Every role is still listed in x-hasura-allowed-roles.
var rolePriority = []string{
	"customer", "merchant", "support_agent", "kyc_analyst", "operations",
	"finance", "risk_analyst", "compliance_officer", "branch_manager",
	"auditor", "platform_admin", "super_admin",
}

// hasuraRoleName maps a database role code to the Hasura role name. Hasura
// reserves the role name "admin" for admin-secret requests and rejects
// permissions configured for it, so the platform ADMIN role is exposed as
// "platform_admin" while SUPER_ADMIN keeps its name.
func hasuraRoleName(code string) string {
	role := strings.ToLower(strings.TrimSpace(code))
	if role == "admin" {
		return "platform_admin"
	}
	return role
}

// auth implements Hasura's webhook authentication mode (GET). Hasura forwards
// the client's Authorization header and the requested X-Hasura-Role header;
// the Go API validates the signed token, confirms the server-side session is
// still live, and returns x-hasura-* session variables derived from the
// current database role assignments.
//
// Hasura's webhook mode accepts only string values in the response (the body
// is decoded as a map of text values), and the effective role is carried in
// x-hasura-role. Unlike JWT mode, Hasura does not enforce an allowed-roles
// list itself, so this handler is the enforcement point: a requested
// X-Hasura-Role is honoured only when the user currently holds that role in
// identity.user_roles. Without the header the least-privileged held role is
// used.
func (h *Handler) auth(c *gin.Context) {
	header := strings.TrimSpace(c.GetHeader("Authorization"))
	if header == "" {
		// Unauthenticated requests are executed as Hasura's `anonymous` role,
		// which only has the register/login/password-reset Actions and no
		// table permissions. Requests that do carry credentials but fail
		// validation are rejected outright below.
		writeJSON(c, http.StatusOK, gin.H{
			"x-hasura-role":          "anonymous",
			"x-hasura-default-role":  "anonymous",
			"x-hasura-allowed-roles": "anonymous",
		})
		return
	}
	raw := bearerToken(header)
	if raw == "" {
		writeJSON(c, http.StatusUnauthorized, gin.H{"error": "malformed authorization header"})
		return
	}
	p, err := h.identity.ValidatePrincipal(c.Request.Context(), raw)
	if err != nil {
		writeJSON(c, http.StatusUnauthorized, gin.H{"error": "invalid or expired session"})
		return
	}
	claims, err := h.claims(c.Request.Context(), p.UserID)
	if err != nil {
		h.log.Error().Err(err).Str("user_id", p.UserID).Msg("hasura auth hook failed to load roles")
		writeJSON(c, http.StatusInternalServerError, gin.H{"error": "unable to resolve roles"})
		return
	}
	if len(claims.allowedRoles) == 0 {
		writeJSON(c, http.StatusUnauthorized, gin.H{"error": "no roles assigned"})
		return
	}
	effectiveRole := claims.defaultRole
	if requested := strings.ToLower(strings.TrimSpace(c.GetHeader("X-Hasura-Role"))); requested != "" {
		if !slices.Contains(claims.allowedRoles, requested) {
			writeJSON(c, http.StatusUnauthorized, gin.H{"error": "requested role is not assigned to this user"})
			return
		}
		effectiveRole = requested
	}
	response := gin.H{
		"x-hasura-role":          effectiveRole,
		"x-hasura-user-id":       p.UserID,
		"x-hasura-session-id":    p.SessionID,
		"x-hasura-default-role":  claims.defaultRole,
		"x-hasura-allowed-roles": strings.Join(claims.allowedRoles, ","),
	}
	if claims.tenantID != "" {
		response["x-hasura-tenant-id"] = claims.tenantID
	}
	writeJSON(c, http.StatusOK, response)
}

type hasuraClaims struct {
	tenantID     string
	allowedRoles []string
	defaultRole  string
}

func (h *Handler) claims(ctx context.Context, userID string) (hasuraClaims, error) {
	var out hasuraClaims
	if err := h.db.QueryRow(ctx, `SELECT coalesce(tenant_id::text,'') FROM identity.users WHERE id=$1::uuid`, userID).Scan(&out.tenantID); err != nil {
		return hasuraClaims{}, err
	}
	rows, err := h.db.Query(ctx, `
		SELECT DISTINCT lower(r.code)
		FROM identity.user_roles ur
		JOIN identity.roles r ON r.id = ur.role_id
		WHERE ur.user_id = $1::uuid AND (ur.expires_at IS NULL OR ur.expires_at > now())`, userID)
	if err != nil {
		return hasuraClaims{}, err
	}
	defer rows.Close()
	held := map[string]bool{}
	for rows.Next() {
		var code string
		if err := rows.Scan(&code); err != nil {
			return hasuraClaims{}, err
		}
		if role := hasuraRoleName(code); role != "" {
			held[role] = true
		}
	}
	if err := rows.Err(); err != nil {
		return hasuraClaims{}, err
	}
	// Order allowed roles by privilege priority, then alphabetically for any
	// custom role not present in the priority list.
	for _, role := range rolePriority {
		if held[role] {
			out.allowedRoles = append(out.allowedRoles, role)
			delete(held, role)
		}
	}
	extras := make([]string, 0, len(held))
	for role := range held {
		extras = append(extras, role)
	}
	sort.Strings(extras)
	out.allowedRoles = append(out.allowedRoles, extras...)
	if len(out.allowedRoles) > 0 {
		out.defaultRole = out.allowedRoles[0]
	}
	return out, nil
}
