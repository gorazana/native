package native

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorazana/core/contracts"
)

type directoryStub struct {
	tenant contracts.TenantSummary
	err    error
}

func (d *directoryStub) Tenant(context.Context, uint) (contracts.TenantSummary, error) {
	return d.tenant, d.err
}
func (*directoryStub) Tenants(context.Context, []uint) (map[uint]contracts.TenantSummary, error) {
	panic("unexpected batch lookup")
}
func (*directoryStub) Search(context.Context, string, int) ([]contracts.TenantSummary, error) {
	panic("unexpected search")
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

func TestTenantPinRequiresActiveSingleOrganisationAndDistinctDomain(t *testing.T) {
	directory := &directoryStub{tenant: contracts.TenantSummary{ID: 7, Status: "active", Domains: []string{"tenant.test"}}}
	valid := OriginOptions{Origin: "wails://localhost", BackendOrigin: "https://tenant.test", TenancyPresent: true, OrganisationMode: "single", DefaultTenantID: 7, Tenant: &TenantSettings{ID: 7, Host: "tenant.test"}, Directory: directory, LandlordHosts: []string{"landlord.test"}}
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
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest("GET", "wails://localhost/", nil))
	if w.Code != 204 {
		t.Fatal(w.Code)
	}
	for _, mutate := range []func(*OriginOptions){
		func(o *OriginOptions) { o.OrganisationMode = "multi" }, func(o *OriginOptions) { o.DefaultTenantID = 8 }, func(o *OriginOptions) { o.Directory = nil }, func(o *OriginOptions) { o.LandlordHosts = []string{"tenant.test"} }, func(o *OriginOptions) { o.Tenant = nil }, func(o *OriginOptions) { o.TenancyPresent = false },
	} {
		bad := valid
		mutate(&bad)
		if _, err := NewOriginHandler(next, bad); err == nil {
			t.Fatal("accepted invalid tenant configuration")
		}
	}
	for _, state := range []string{"suspended", "archived", "", "moving"} {
		directory.tenant.Status = state
		if _, err := NewOriginHandler(next, valid); err == nil {
			t.Fatalf("accepted status %q", state)
		}
	}
	directory.tenant.Status = "active"
	directory.err = errors.New("lookup unavailable")
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest("GET", "wails://localhost/", nil))
	if w.Code != 503 {
		t.Fatal("did not fail closed after lookup failed")
	}
	directory.err = nil
	directory.tenant.Domains = []string{"other.test"}
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest("GET", "wails://localhost/", nil))
	if w.Code != 503 {
		t.Fatal("accepted changed domain ownership")
	}
}
