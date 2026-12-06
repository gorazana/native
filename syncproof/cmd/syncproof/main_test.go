package main

import (
	"context"
	"testing"

	"github.com/gorazana/core/kernel/scope"
)

func TestFixtureAccessUsesKernelScope(t *testing.T) {
	for _, tt := range []struct {
		name       string
		ctx        context.Context
		actor      uint
		permission string
		allowed    bool
	}{
		{"device a", scope.WithTenant(t.Context(), 7), 41, "notes.write", true},
		{"device b", scope.WithTenant(t.Context(), 7), 42, "notes.read", true},
		{"missing tenant", t.Context(), 41, "notes.read", false},
		{"other tenant", scope.WithTenant(t.Context(), 8), 41, "notes.read", false},
		{"unknown actor", scope.WithTenant(t.Context(), 7), 51, "notes.read", false},
		{"unknown permission", scope.WithTenant(t.Context(), 7), 41, "notes.admin", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			allowed, err := (fixtureAccess{}).Allows(scope.WithActor(tt.ctx, scope.Actor{ID: scope.ActorID(tt.actor), Kind: scope.User}), tt.permission)
			if err != nil || allowed != tt.allowed {
				t.Fatalf("Allows = %v, %v; want %v, nil", allowed, err, tt.allowed)
			}
		})
	}
}
