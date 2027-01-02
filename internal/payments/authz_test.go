package payments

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
			name:    "settlement role without payment.create cannot create payment for another customer",
			auth:    stubAuthorizer{"payment.read": true, "payment.refund": true, "settlement.manage": true, "reconciliation.run": true},
			perm:    "payment.create",
			allowed: false,
		},
		{
			name:    "customer with payment.create alone cannot access another customer's payment",
			auth:    stubAuthorizer{"payment.create": true, "payment.read": true},
			perm:    "payment.create",
			allowed: false,
		},
		{
			name:    "admin with payment.create and elevated role can create for another customer",
			auth:    stubAuthorizer{"payment.create": true, "settlement.manage": true},
			perm:    "payment.create",
			allowed: true,
		},
		{
			name:    "operations with payment.read and elevated role can read",
			auth:    stubAuthorizer{"payment.read": true, "settlement.manage": true},
			perm:    "payment.read",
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
