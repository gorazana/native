package native

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorazana/core/contracts/security"
	"github.com/gorazana/core/contracts/tenancy"
	tenancyfake "github.com/gorazana/core/contracts/tenancy/fake"
	"github.com/gorazana/core/kernel/errs"
	"github.com/gorazana/core/kernel/scope"
)

// hostTenants is the tenancy fake of a single-tenant application whose
// hosts map as the test says (the fake's single mode enters the tenant for
// every host). A host of tenant 0 is an installation host; a host of a
// tenant the fake does not hold is entered without a lock, so the check of
// the entered id itself is what refuses it.
type hostTenants struct {
	*tenancyfake.Tenants
	hosts map[string]scope.TenantID
}

func (h hostTenants) EnterHost(ctx context.Context, req security.Request) (context.Context, func(), error) {
	id, ok := h.hosts[req.Host()]
	switch {
	case !ok:
		return nil, nil, errs.New(errs.NotFound, "test.unknown_host", "")
	case id == 0:
		return ctx, func() {}, nil
	}
	if found, err := h.Find(ctx, id); err == nil && len(found) == 1 {
		return h.Enter(ctx, id)
	}
	return scope.WithTenant(ctx, id), func() {}, nil
}

func TestOriginAdapterPreservesRequestSecurityAndMapsRedirects(t *testing.T) {
	handler, err := NewOriginHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "native.invalid" || r.URL.Scheme != "https" || r.TLS == nil {
			t.Fatal("request not represented as mapped origin")
		}
		if r.Header.Get("Origin") != "https://native.invalid" || r.Header.Get("Referer") != "https://native.invalid/form?a=1" {
			t.Fatal("same-origin security headers were not mapped")
		}
		if r.Header.Get("Cookie") != "session=value" || r.Header.Get("X-CSRF-TOKEN") != "token" || r.Header.Get("X-Inertia") != "true" {
			t.Fatal("application security headers changed")
		}
		body, _ := io.ReadAll(r.Body)
		if string(body) != "field=value" || r.Method != "POST" {
			t.Fatal("form body changed")
		}
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'")
		w.Header().Add("Set-Cookie", "session=next; Path=/; Secure; HttpOnly; SameSite=Lax")
		w.Header().Set("Location", "https://native.invalid/dashboard")
		w.Header().Set("X-Inertia-Location", "https://native.invalid/reload")
		w.WriteHeader(http.StatusSeeOther)
	}), OriginOptions{Origin: "wails://localhost", BackendOrigin: "https://native.invalid"})
	if err != nil {
		t.Fatal(err)
	}
	for _, serverForm := range []bool{false, true} {
		r := httptest.NewRequest(http.MethodPost, "wails://localhost/form", strings.NewReader("field=value"))
		if serverForm {
			r.URL.Scheme, r.URL.Host = "", ""
		}
		r.Header.Set("Origin", "wails://localhost")
		r.Header.Set("Referer", "wails://localhost/form?a=1")
		r.Header.Set("Cookie", "session=value")
		r.Header.Set("X-CSRF-TOKEN", "token")
		r.Header.Set("X-Inertia", "true")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != 303 || w.Header().Get("Location") != "wails://localhost/dashboard" || w.Header().Get("X-Inertia-Location") != "wails://localhost/reload" {
			t.Fatalf("redirect not mapped: %d %v", w.Code, w.Header())
		}
		if w.Header().Get("Content-Security-Policy") != "default-src 'self'; script-src 'self'" || w.Header().Get("Set-Cookie") != "session=next; Path=/; Secure; HttpOnly; SameSite=Lax" {
			t.Fatal("security response was weakened")
		}
	}
}

func TestOriginRejectsForeignOriginsAndForwardedHeaders(t *testing.T) {
	handler, err := NewOriginHandler(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Fatal("invalid origin reached backend") }), OriginOptions{Origin: "wails://localhost", BackendOrigin: "https://native.invalid"})
	if err != nil {
		t.Fatal(err)
	}
	for _, address := range []string{"https://localhost/a", "wails://evil.test/a", "wails://localhost:80/a", "wails://localhost.evil.test/a"} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("GET", address, nil))
		if w.Code != 403 {
			t.Fatalf("accepted %s", address)
		}
	}
	for key, value := range map[string]string{"Origin": "https://evil.test", "Referer": "https://evil.test/a", "X-Forwarded-Host": "native.invalid", "Forwarded": "host=native.invalid"} {
		r := httptest.NewRequest("GET", "wails://localhost/a", nil)
		r.Header.Set(key, value)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != 403 {
			t.Fatalf("accepted %s", key)
		}
	}
}

func TestOriginRequiresTheActiveSingleTenantOfTheMappedHost(t *testing.T) {
	fake := tenancyfake.NewSingleTenants(7, "Tenant")
	tenants := hostTenants{Tenants: fake, hosts: map[string]scope.TenantID{"tenant.test": 7, "landlord.test": 0, "other.test": 8}}
	valid := OriginOptions{Origin: "wails://localhost", BackendOrigin: "https://tenant.test", Tenant: &TenantSettings{ID: 7, Host: "tenant.test"}, Tenants: tenants}
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "tenant.test" {
			t.Fatal("incorrect mapped host")
		}
		w.WriteHeader(204)
	})
	handler, err := NewOriginHandler(next, valid)
	if err != nil {
		t.Fatal(err)
	}
	if held := fake.Held(7); held != 0 {
		t.Fatalf("startup check kept the tenant's shared lock: %d holders", held)
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest("GET", "wails://localhost/", nil))
	if w.Code != 204 {
		t.Fatal(w.Code)
	}
	if held := fake.Held(7); held != 0 {
		t.Fatalf("request check kept the tenant's shared lock: %d holders", held)
	}
	// The pin is optional: Single names the tenant.
	unpinned := valid
	unpinned.Tenant = nil
	if _, err := NewOriginHandler(next, unpinned); err != nil {
		t.Fatalf("refused an unpinned single tenant: %v", err)
	}
	multi := tenancyfake.NewTenants()
	multi.Add(tenancy.Tenant{ID: 7, Name: "Tenant", Active: true}, "tenant.test")
	for name, mutate := range map[string]func(*OriginOptions){
		"several tenants":       func(o *OriginOptions) { o.Tenants = multi },
		"pin of another tenant": func(o *OriginOptions) { o.Tenant = &TenantSettings{ID: 8, Host: "tenant.test"} },
		"landlord host":         func(o *OriginOptions) { o.BackendOrigin, o.Tenant = "https://landlord.test", nil },
		"host of another":       func(o *OriginOptions) { o.BackendOrigin, o.Tenant = "https://other.test", nil },
		"unknown host":          func(o *OriginOptions) { o.BackendOrigin, o.Tenant = "https://unknown.test", nil },
		"pin without tenants":   func(o *OriginOptions) { o.Tenants = nil },
	} {
		bad := valid
		mutate(&bad)
		if _, err := NewOriginHandler(next, bad); err == nil {
			t.Fatalf("%s: accepted invalid tenant configuration", name)
		}
	}
	inactive := tenancyfake.NewSingleTenants(7, "Tenant")
	inactive.Add(tenancy.Tenant{ID: 7, Name: "Tenant", Active: false})
	bad := valid
	bad.Tenants = hostTenants{Tenants: inactive, hosts: tenants.hosts}
	if _, err := NewOriginHandler(next, bad); err == nil {
		t.Fatal("accepted an inactive tenant")
	}
	// Single's error fails the operation that asked; it is never read as
	// several tenants (ADR-23 R60.1).
	unavailable := errs.New(errs.Unavailable, "tenancy.single.unavailable", "")
	fake.FailSingle(unavailable)
	if _, err := NewOriginHandler(next, valid); !errors.Is(err, unavailable) {
		t.Fatalf("startup did not fail with Single's error: %v", err)
	}
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest("GET", "wails://localhost/", nil))
	if w.Code != 503 {
		t.Fatal("did not fail closed after Single failed")
	}
	fake.FailSingle(nil)
	delete(tenants.hosts, "tenant.test")
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest("GET", "wails://localhost/", nil))
	if w.Code != 503 {
		t.Fatal("accepted a host that no longer resolves to the tenant")
	}
}
