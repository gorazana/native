package native

import "testing"

func TestDeviceBridgeOnlyAdvertisesAndOpensHTTPLinks(t *testing.T) {
	called := ""
	service := NewDeviceService(func(raw string) error { called = raw; return nil })
	features := service.Capabilities()
	if !features.OpenExternal || features.FileDialog || features.Notification || features.Tray || features.Menu {
		t.Fatal("unsupported device capability advertised")
	}
	for _, raw := range []string{"file:///etc/passwd", "javascript:alert(1)", "mailto:me@example.test", "custom://run", "https://user:password@example.test", "/relative"} {
		if err := service.OpenExternal(raw); err == nil || called != "" {
			t.Fatalf("accepted unsupported URL %q", raw)
		}
	}
	if err := service.OpenExternal("https://example.test/help#topic"); err != nil || called != "https://example.test/help#topic" {
		t.Fatalf("HTTP URL: %s %v", called, err)
	}
	if NewDeviceService(nil).Capabilities().OpenExternal {
		t.Fatal("missing device service must be hidden")
	}
	if err := NewDeviceService(nil).OpenExternal("https://example.test"); err == nil {
		t.Fatal("missing service invoked")
	}
}
