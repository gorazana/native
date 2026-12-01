//go:build native

// Package desktop is the tagged Wails adapter. Ordinary web builds do not
// import Wails, GTK/WebKit or any desktop-specific system dependencies.
package desktop

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sync"

	"github.com/gorazana/core/contracts"
	"github.com/gorazana/core/target"
	"github.com/gorazana/native"
	"github.com/gorazana/native/internal/lifecycle"
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

// Run owns the desktop lifetime. Client branches before OpenBackend's factory;
// embedded modes forward assets directly to the ordinary decorated handler.
func Run(ctx context.Context, prepared *native.Prepared, factory native.BackendFactory) error {
	if ctx == nil {
		return errors.New("native requires a process context")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if os.Getenv("FRONTEND_DEVSERVER_URL") != "" {
		return errors.New("native serves the application in-process; FRONTEND_DEVSERVER_URL must be unset")
	}
	backend, err := native.OpenBackend(prepared, factory)
	if err != nil {
		return err
	}
	webviewCache := filepath.Join(prepared.Paths.Cache, "webview")
	if err := os.MkdirAll(webviewCache, 0700); err != nil {
		return err
	}
	if runtime.GOOS == "linux" {
		// GTK/WebKit's default website store follows these process roots.
		// In client mode all WebView state belongs to the cache, not app data.
		for _, name := range []string{"XDG_CACHE_HOME", "XDG_DATA_HOME"} {
			if err := os.Setenv(name, webviewCache); err != nil {
				return err
			}
		}
	}
	var handler http.Handler = http.NotFoundHandler()
	url := prepared.Settings.RemoteURL
	if backend != nil {
		handler, url = backend.Handler, "/"
	}
	var runBackend func(context.Context) error
	if backend != nil {
		runBackend = func(ctx context.Context) error { return target.Run(ctx, backend.Application) }
	}
	life := lifecycle.New(ctx, runBackend)
	defer life.Stop()
	var app *application.App
	var services []application.Service
	if backend != nil {
		device := native.NewDeviceService(func(raw string) error { return app.Browser.OpenURL(raw) })
		services = append(services, application.NewService(device))
		backend.Application.Instance(contracts.DeviceCapabilitiesBinding, device)
	}
	app = application.New(application.Options{
		Name:       prepared.Settings.Window.Title,
		Assets:     application.AssetOptions{Handler: handler, DisableLogging: true},
		Services:   services,
		Mac:        application.MacOptions{ApplicationShouldTerminateAfterLastWindowClosed: true},
		Windows:    application.WindowsOptions{WebviewUserDataPath: webviewCache},
		OnShutdown: func() { _ = life.Stop() },
	})
	ready := make(chan struct{})
	var readyOnce sync.Once
	app.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(*application.ApplicationEvent) {
		readyOnce.Do(func() { close(ready); life.Start() })
	})
	if runtime.GOOS == "ios" {
		// UIKit owns termination on iOS; the pinned Wails signal handler is a
		// no-op there. Drain application workers when its termination event is
		// delivered. OS force termination still cannot guarantee a callback.
		app.Event.OnApplicationEvent(events.IOS.ApplicationWillTerminate, func(*application.ApplicationEvent) { _ = life.Stop() })
	}
	go func() {
		// Quit before the Wails event loop exists is ineffective. Even an early
		// cancellation waits for readiness, or exits if Run fails before it.
		select {
		case <-ready:
		case <-app.Context().Done():
			return
		}
		select {
		case <-life.Context().Done():
			select {
			case <-app.Context().Done():
				return
			default:
			}
			app.Quit()
		case <-app.Context().Done():
		}
	}()
	app.Window.NewWithOptions(application.WebviewWindowOptions{
		Title: prepared.Settings.Window.Title, URL: url,
		Width: prepared.Settings.Window.Width, Height: prepared.Settings.Window.Height,
	})
	err = app.Run()
	return errors.Join(err, life.Stop())
}
