package native

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strings"

	"github.com/gorazana/core/target"
)

// Settings is the per-installation configuration. Database passwords belong in
// the private settings file, never in a package manifest or build argument.
type Settings struct {
	Mode          target.Mode      `json:"mode"`
	RemoteURL     string           `json:"remote_url,omitempty"`
	BackendOrigin string           `json:"backend_origin"`
	Tenant        *TenantSettings  `json:"tenant,omitempty"`
	Database      DatabaseSettings `json:"database,omitempty"`
	Window        WindowSettings   `json:"window"`
}

type TenantSettings struct {
	ID   uint   `json:"id"`
	Host string `json:"host"`
}

type DatabaseSettings struct {
	Host     string `json:"host,omitempty"`
	Port     int    `json:"port,omitempty"`
	Database string `json:"database,omitempty"`
	Username string `json:"username,omitempty"`
	Password string `json:"password,omitempty"`
	SSLMode  string `json:"sslmode,omitempty"`
	Schema   string `json:"schema,omitempty"`
}

type WindowSettings struct {
	Title  string `json:"title"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

func DefaultSettings(appID string) Settings {
	return Settings{
		Mode: target.Local, BackendOrigin: "https://native.invalid",
		Window:   WindowSettings{Title: appID, Width: 1200, Height: 800},
		Database: DatabaseSettings{Port: 5432, SSLMode: "verify-full", Schema: "public"},
	}
}

// DecodeSettings rejects unknown fields, trailing values and invalid modes.
func DecodeSettings(reader io.Reader, appID string) (Settings, error) {
	s := DefaultSettings(appID)
	d := json.NewDecoder(io.LimitReader(reader, 64<<10))
	d.DisallowUnknownFields()
	if err := d.Decode(&s); err != nil {
		return Settings{}, fmt.Errorf("native settings: %w", err)
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return Settings{}, errors.New("native settings must contain one JSON object")
	}
	return s, s.Validate()
}

func (s Settings) Validate() error {
	switch s.Mode {
	case target.Local, target.Client, target.RemoteDB, target.Synced:
	default:
		return errors.New("native mode must be local, client, remote-db or synced")
	}
	if s.Window.Width < 320 || s.Window.Height < 240 || s.Window.Width > 16384 || s.Window.Height > 16384 || strings.TrimSpace(s.Window.Title) == "" {
		return errors.New("native window requires a title and dimensions between 320x240 and 16384x16384")
	}
	if s.Mode == target.Client || s.Mode == target.Synced {
		if _, err := remoteURL(s.RemoteURL); err != nil {
			return err
		}
	}
	if s.Mode == target.Client {
		if s.Tenant != nil || s.Database.Host != "" || s.Database.Database != "" || s.Database.Password != "" || s.Database.Username != "" {
			return errors.New("client mode does not accept a local tenant or database")
		}
		return nil
	}
	backend, err := exactOrigin(s.BackendOrigin)
	if err != nil || backend.Scheme != "https" {
		return errors.New("native backend_origin must be an exact HTTPS origin")
	}
	if s.Tenant != nil {
		if s.Tenant.ID == 0 || !validHost(s.Tenant.Host) || backend.Host != s.Tenant.Host {
			return errors.New("native tenant needs a nonzero ID and an exact host matching backend_origin")
		}
	}
	if s.Mode == target.RemoteDB {
		db := s.Database
		if strings.TrimSpace(db.Host) == "" || strings.ContainsAny(db.Host, "/\\\r\n\t ") || db.Port < 1 || db.Port > 65535 || db.Database == "" || db.Username == "" {
			return errors.New("remote-db requires PostgreSQL host, port, database and username")
		}
		switch db.SSLMode {
		case "disable", "require", "verify-ca", "verify-full":
		default:
			return errors.New("remote-db sslmode must be disable, require, verify-ca or verify-full")
		}
	}
	return nil
}

func remoteURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" || u.Opaque != "" {
		return nil, errors.New("native remote_url requires an absolute HTTPS URL without credentials or a fragment")
	}
	if u.Scheme != "https" {
		ip := net.ParseIP(u.Hostname())
		if u.Scheme != "http" || !(u.Hostname() == "localhost" || ip != nil && ip.IsLoopback()) {
			return nil, errors.New("native remote_url requires HTTPS; HTTP is allowed only on loopback for development")
		}
	}
	return u, nil
}

func exactOrigin(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" || u.String() != raw || u.Host != strings.ToLower(u.Host) {
		return nil, errors.New("expected an exact origin without path, credentials, query or fragment")
	}
	if !validHost(u.Host) {
		return nil, errors.New("origin host is invalid")
	}
	return u, nil
}

func validHost(host string) bool {
	if host == "" || strings.ContainsAny(host, "/\\@?#% \t\r\n") || host != strings.ToLower(host) || strings.HasSuffix(host, ".") {
		return false
	}
	u, err := url.Parse("https://" + host)
	return err == nil && u.Host == host && u.Hostname() != "" && u.Port() == ""
}
