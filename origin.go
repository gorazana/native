package native

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"reflect"

	"github.com/gorazana/core/contracts/tenancy"
	"github.com/gorazana/core/kernel/scope"
)

// PlatformOrigin mirrors the pinned Wails v3.0.0 platform asset origins.
// A platform is explicit so headless tests do not require a WebView.
func PlatformOrigin(platform string) (string, error) {
	switch platform {
	case "linux", "darwin", "ios":
		return "wails://localhost", nil
	case "windows":
		return "http://wails.localhost", nil
	case "android":
		return "https://wails.localhost", nil
	default:
		return "", errors.New("native origin is unsupported on this platform")
	}
}

type OriginOptions struct {
	Origin        string
	BackendOrigin string
	// Tenant optionally pins the single tenant's id and host; when set it
	// must name the tenant tenancy.Tenants.Single reports.
	Tenant *TenantSettings
	// Tenants is the application's tenancy.tenants (core's default or an
	// installed store owner). OpenBackend always sets it; without it no
	// tenant is checked and no pin is accepted.
	Tenants tenancy.Tenants
}

// NewOriginHandler maps exactly one Wails origin to the configured application
// host. The application must run exactly one tenant (tenancy.Tenants.Single,
// ADR-23 R60.1); an error of Single fails the check that asked and is never
// read as several tenants. The mapped host must resolve to that tenant, which
// must be active. Core's tenant stage then resolves the mapped host and
// installs the tenant in the request scope; Native never injects it.
// Mount it only in Wails' in-process asset server, never on a TCP listener:
// Wails removes URL.Scheme/Host after validating the WebView URI and retains
// Request.Host. Both that server-form request and a full exact URL are accepted.
func NewOriginHandler(next http.Handler, options OriginOptions) (http.Handler, error) {
	if next == nil {
		return nil, errors.New("native application handler is required")
	}
	if options.Tenant != nil {
		pin := *options.Tenant
		options.Tenant = &pin
	}
	source, err := exactOrigin(options.Origin)
	if err != nil {
		return nil, err
	}
	if options.Origin != "wails://localhost" && options.Origin != "http://wails.localhost" && options.Origin != "https://wails.localhost" {
		return nil, errors.New("native origin must exactly match a pinned Wails asset origin")
	}
	backend, err := exactOrigin(options.BackendOrigin)
	if err != nil || backend.Scheme != "https" {
		return nil, errors.New("native mapped origin must be an exact HTTPS origin")
	}
	if !missing(options.Tenants) {
		if err := checkSingleTenant(context.Background(), options, backend.Host); err != nil {
			return nil, err
		}
	} else if options.Tenant != nil {
		return nil, errors.New("native tenant pin supplied without the tenancy.tenants capability")
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL == nil || r.Host != source.Host || (r.URL.Scheme != "" || r.URL.Host != "") && (r.URL.Scheme != source.Scheme || r.URL.Host != source.Host) || r.URL.User != nil || r.URL.Opaque != "" || r.URL.Fragment != "" {
			http.Error(w, "native origin refused", http.StatusForbidden)
			return
		}
		for _, header := range []string{"Forwarded", "X-Forwarded-Host", "X-Forwarded-Proto", "X-Forwarded-For", "X-Original-Host"} {
			if len(r.Header.Values(header)) != 0 {
				http.Error(w, "native forwarded origin refused", http.StatusForbidden)
				return
			}
		}
		if origin := r.Header.Get("Origin"); len(r.Header.Values("Origin")) > 1 || origin != "" && origin != source.String() {
			http.Error(w, "native request origin refused", http.StatusForbidden)
			return
		}
		var referer *url.URL
		if len(r.Header.Values("Referer")) > 1 {
			http.Error(w, "native request referer refused", http.StatusForbidden)
			return
		}
		if raw := r.Header.Get("Referer"); raw != "" {
			var parseErr error
			referer, parseErr = url.Parse(raw)
			if parseErr != nil || referer.Scheme != source.Scheme || referer.Host != source.Host || referer.User != nil {
				http.Error(w, "native request referer refused", http.StatusForbidden)
				return
			}
		}
		if !missing(options.Tenants) {
			if err := checkSingleTenant(r.Context(), options, backend.Host); err != nil {
				http.Error(w, "native tenant unavailable", http.StatusServiceUnavailable)
				return
			}
		}
		mapped := r.Clone(r.Context())
		mapped.URL.Scheme, mapped.URL.Host, mapped.Host = backend.Scheme, backend.Host, backend.Host
		mapped.TLS = &tls.ConnectionState{HandshakeComplete: true}
		if mapped.Header.Get("Origin") != "" {
			mapped.Header.Set("Origin", backend.String())
		}
		if referer != nil {
			referer.Scheme, referer.Host = backend.Scheme, backend.Host
			mapped.Header.Set("Referer", referer.String())
		}
		next.ServeHTTP(&originResponse{ResponseWriter: w, source: source, backend: backend}, mapped)
	}), nil
}

// checkSingleTenant requires exactly one tenant (Single's error fails the
// check), the optional pin to name it, the tenant to be active and host to
// enter it (not to the installation or another tenant).
func checkSingleTenant(ctx context.Context, options OriginOptions, host string) error {
	id, single, err := options.Tenants.Single(ctx)
	if err != nil {
		return fmt.Errorf("native single tenant: %w", err)
	}
	if !single || id == 0 {
		return errors.New("native requires an application that runs exactly one tenant")
	}
	if options.Tenant != nil && (scope.TenantID(options.Tenant.ID) != id || options.Tenant.Host != host) {
		return errors.New("native tenant pin does not name the application's single tenant")
	}
	found, err := options.Tenants.Find(ctx, id)
	if err != nil {
		return fmt.Errorf("native single tenant lookup: %w", err)
	}
	if tenant, ok := found[id]; !ok || tenant.ID != id || !tenant.Active {
		return errors.New("native single tenant is unavailable")
	}
	// EnterHost maps the host and enters its tenant in one call (ADR-23
	// R61.1); the check needs only the entered id, so release at once.
	scoped, release, err := options.Tenants.EnterHost(ctx, hostRequest(host))
	if err != nil {
		return fmt.Errorf("native mapped host: %w", err)
	}
	resolved := scope.From(scoped).Tenant
	release()
	if resolved != id {
		return errors.New("native mapped host does not belong to the single tenant")
	}
	return nil
}

// hostRequest is the security.Request of the mapped host alone: no header,
// cookie or session takes part in resolving it.
type hostRequest string

func (h hostRequest) Host() string        { return string(h) }
func (hostRequest) Header(string) string  { return "" }
func (hostRequest) Cookie(string) string  { return "" }
func (hostRequest) Session(string) string { return "" }

func missing(value any) bool {
	if value == nil {
		return true
	}
	v := reflect.ValueOf(value)
	switch v.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return v.IsNil()
	}
	return false
}

type originResponse struct {
	http.ResponseWriter
	source, backend *url.URL
	wroteHeader     bool
}

func (w *originResponse) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w *originResponse) WriteHeader(status int) {
	if w.wroteHeader {
		return
	}
	w.wroteHeader = true
	for _, name := range []string{"Location", "X-Inertia-Location"} {
		if raw := w.Header().Get(name); raw != "" {
			u, err := url.Parse(raw)
			if err == nil && u.User == nil && (u.Scheme == w.backend.Scheme || u.Scheme == "") && u.Host == w.backend.Host {
				u.Scheme, u.Host = w.source.Scheme, w.source.Host
				w.Header().Set(name, u.String())
			}
		}
	}
	// CSP, Set-Cookie and CSRF responses are deliberately unchanged.
	w.ResponseWriter.WriteHeader(status)
}
func (w *originResponse) Write(data []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(data)
}
func (w *originResponse) Flush() {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	_ = http.NewResponseController(w.ResponseWriter).Flush()
}
