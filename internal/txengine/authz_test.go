package txengine

import (
	"context"
	"errors"
	"testing"
)

type stubAuthorizer map[string]bool

func (a stubAuthorizer) HasPermission(_ context.Context, _ Principal, permission, _, _, _ string) (bool, error) {
	return a[permission], nil
}

func TestCanAccessOwnerRequiresOperationAndAuthorizePermission(t *testing.T) {
	ctx := context.Background()
	p := Principal{UserID: "actor-1", TenantID: "tenant-1"}

	cases := []struct {
		name    string
		auth    stubAuthorizer
		perm    string
		allowed bool
	}{
		{
			name:    "operations with authorize only cannot create transfer for another customer",
			auth:    stubAuthorizer{"transaction.authorize": true, "transaction.cancel": true, "transaction.read": true},
			perm:    "transaction.create",
			allowed: false,
		},
		{
			name:    "customer with transaction.create alone cannot access another customer's transaction",
			auth:    stubAuthorizer{"transaction.create": true},
			perm:    "transaction.create",
			allowed: false,
		},
		{
			name:    "admin with create and authorize can create for another customer",
			auth:    stubAuthorizer{"transaction.create": true, "transaction.authorize": true},
			perm:    "transaction.create",
			allowed: true,
		},
		{
			name:    "operations with cancel and authorize can cancel another customer's pending transaction",
			auth:    stubAuthorizer{"transaction.cancel": true, "transaction.authorize": true},
			perm:    "transaction.cancel",
			allowed: true,
		},
		{
			name:    "finance with reverse and authorize can reverse",
			auth:    stubAuthorizer{"transaction.reverse": true, "transaction.authorize": true},
			perm:    "transaction.reverse",
			allowed: true,
		},
		{
			name:    "auditor with transaction.read and ledger.read can read",
			auth:    stubAuthorizer{"transaction.read": true, "ledger.read": true},
			perm:    "transaction.read",
			allowed: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := &Engine{auth: tc.auth}
			err := e.canAccessOwner(ctx, p, tc.perm, "resource-1", "owner-1", "tenant-1")
			if tc.allowed && err != nil {
				t.Fatalf("expected access, got %v", err)
			}
			if !tc.allowed && !errors.Is(err, ErrForbidden) {
				t.Fatalf("expected ErrForbidden, got %v", err)
			}
		})
	}
}
