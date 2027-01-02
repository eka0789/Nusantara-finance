package financial

import (
	"context"
	"errors"
	"testing"
)

type stubAuthorizer map[string]bool

func (a stubAuthorizer) HasPermission(_ context.Context, _ Principal, permission, _, _, _ string) (bool, error) {
	return a[permission], nil
}

func TestCanAccessOwnerRequiresOperationAndElevatedPermission(t *testing.T) {
	ctx := context.Background()
	p := Principal{UserID: "actor-1", TenantID: "tenant-1"}

	cases := []struct {
		name    string
		auth    stubAuthorizer
		perm    string
		allowed bool
	}{
		{
			name:    "operations with account.manage cannot transfer another customer's wallet",
			auth:    stubAuthorizer{"account.manage": true, "account.read": true, "wallet.read": true, "ledger.read": true},
			perm:    "transfer.create",
			allowed: false,
		},
		{
			name:    "customer with transfer.create alone cannot access another customer's wallet",
			auth:    stubAuthorizer{"transfer.create": true},
			perm:    "transfer.create",
			allowed: false,
		},
		{
			name:    "admin with transfer.create and account.manage can access",
			auth:    stubAuthorizer{"transfer.create": true, "account.manage": true},
			perm:    "transfer.create",
			allowed: true,
		},
		{
			name:    "operations with wallet.create missing is denied wallet provisioning",
			auth:    stubAuthorizer{"account.manage": true, "wallet.read": true},
			perm:    "wallet.create",
			allowed: false,
		},
		{
			name:    "auditor with operation read permission and ledger.read can read",
			auth:    stubAuthorizer{"account.read": true, "wallet.read": true, "ledger.read": true},
			perm:    "wallet.read",
			allowed: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := &Service{auth: tc.auth}
			err := s.canAccessOwner(ctx, p, tc.perm, "resource-1", "owner-1", "tenant-1")
			if tc.allowed && err != nil {
				t.Fatalf("expected access, got %v", err)
			}
			if !tc.allowed && !errors.Is(err, ErrForbidden) {
				t.Fatalf("expected ErrForbidden, got %v", err)
			}
		})
	}
}
