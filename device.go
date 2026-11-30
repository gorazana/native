package native

import (
	"errors"
	"net/url"

	"github.com/gorazana/core/contracts"
)

// DeviceService is the optional device bridge. Only the native-tagged desktop
// adapter registers it with Wails; ordinary web and remote-client pages have
// no service. Unsupported actions remain false in its capability metadata.
type DeviceService struct{ open func(string) error }

func NewDeviceService(open func(string) error) *DeviceService { return &DeviceService{open: open} }

func (s *DeviceService) Capabilities() contracts.DeviceFeatures {
	return contracts.DeviceFeatures{OpenExternal: s != nil && s.open != nil}
}

// OpenExternal only passes absolute HTTP(S) links to the platform browser.
// Files, executables, custom protocols and URL credentials are not supported.
func (s *DeviceService) OpenExternal(raw string) error {
	if s == nil || s.open == nil {
		return errors.New("open externally is unavailable on this target")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Opaque != "" || (u.Scheme != "http" && u.Scheme != "https") {
		return errors.New("open externally requires an absolute HTTP or HTTPS URL without credentials")
	}
	return s.open(u.String())
}

var _ contracts.DeviceCapabilities = (*DeviceService)(nil)
