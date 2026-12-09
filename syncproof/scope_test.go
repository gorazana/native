package syncproof

import (
	"testing"

	"github.com/gorazana/core/kernel/scope"
)

func TestAuthenticatePublishesTrustedKernelScope(t *testing.T) {
	incoming := scope.Scope{
		Tenant:      8,
		Correlation: "native-sync-request",
		Causation:   "native-offline-edit",
		Locale:      "fr-TG",
		TimeZone:    "Africa/Lome",
	}
	ctx := scope.With(t.Context(), incoming)
	server := &Server{access: newAccess()}
	authenticated, principal, err := server.authenticate(ctx, "device-a", 7)
	if err != nil {
		t.Fatal(err)
	}
	if principal != (Principal{TenantID: 7, ActorID: 41}) {
		t.Fatalf("authenticated principal = %#v", principal)
	}
	want := incoming
	want.Tenant = 7
	want.Actor = scope.Actor{ID: 41, Kind: scope.User}
	if got := scope.From(authenticated); got != want {
		t.Fatalf("authenticated scope = %#v, want %#v", got, want)
	}
	if got := scope.From(ctx); got != incoming {
		t.Fatalf("authentication mutated the caller's scope: %#v", got)
	}
}
