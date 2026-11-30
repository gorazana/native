package native

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"strings"

	"github.com/gorazana/core/contracts"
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
	Origin           string
	BackendOrigin    string
	TenancyPresent   bool
	OrganisationMode string
	DefaultTenantID  uint
	Tenant           *TenantSettings
	LandlordHosts    []string
	Directory        contracts.TenantDirectory
}

// NewOriginHandler maps exactly one Wails origin to the configured application
// host. It never creates TenantScope: the ordinary Tenancy middleware resolves
// the mapped domain, performs availability checks and installs that scope.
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
	options.LandlordHosts = append([]string(nil), options.LandlordHosts...)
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
	if options.TenancyPresent {
		if options.OrganisationMode != "single" || options.DefaultTenantID == 0 || options.Tenant == nil || options.Tenant.ID != options.DefaultTenantID || options.Tenant.Host != backend.Host || missing(options.Directory) {
			return nil, errors.New("native Tenancy requires single-organisation mode, a matching persisted default tenant and a directory")
		}
		for _, landlord := range options.LandlordHosts {
			if strings.EqualFold(landlord, backend.Hostname()) || strings.EqualFold(landlord, backend.Host) {
				return nil, errors.New("native tenant host must be distinct from every landlord host")
			}
		}
		if err := checkPinnedTenant(context.Background(), options); err != nil {
			return nil, err
		}
	} else if options.Tenant != nil || options.DefaultTenantID != 0 || !missing(options.Directory) {
		return nil, errors.New("native tenant pin supplied without an installed Tenancy capability")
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
		if options.TenancyPresent {
			if err := checkPinnedTenant(r.Context(), options); err != nil {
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

func checkPinnedTenant(ctx context.Context, options OriginOptions) error {
	tenant, err := options.Directory.Tenant(ctx, options.Tenant.ID)
	if err != nil {
		return fmt.Errorf("native pinned tenant lookup: %w", err)
	}
	if tenant.ID != options.Tenant.ID || tenant.Status != "active" {
		return errors.New("native pinned tenant is unavailable")
	}
	for _, host := range tenant.Domains {
		if host == options.Tenant.Host {
			return nil
		}
	}
	return errors.New("native pinned host does not belong to the default tenant")
}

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
