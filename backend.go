package native

import (
	"errors"
	"net/http"
	"runtime"

	"github.com/goravel/framework/contracts/foundation"
	"github.com/gorazana/core/contracts"
	"github.com/gorazana/core/http/server"
	"github.com/gorazana/core/module"
	"github.com/gorazana/core/target"
)

// BackendFactory is invoked only in modes which own an application process.
// The generated factory calls bootstrap.SetupFor(options).Create().
type BackendFactory func(target.Options) foundation.Application

type Backend struct {
	Application foundation.Application
	Handler     http.Handler
}

// OpenBackend returns nil in client mode without invoking factory or opening
// any database. It constructs the normal application handler in other modes;
// target.Run owns runner startup and shutdown separately.
func OpenBackend(prepared *Prepared, factory BackendFactory) (*Backend, error) {
	if prepared == nil {
		return nil, errors.New("native preparation is required")
	}
	if err := prepared.Settings.Validate(); err != nil {
		return nil, err
	}
	if prepared.Settings.Mode == "client" {
		return nil, nil
	}
	if factory == nil {
		return nil, errors.New("native backend factory is required")
	}
	options := prepared.TargetOptions()
	if err := options.Validate(module.NewRegistry(Module())); err != nil {
		return nil, err
	}
	app := factory(options)
	if missing(app) {
		return nil, errors.New("native backend factory returned no application")
	}
	handler, err := server.Handler(app)
	if err != nil {
		return nil, err
	}
	origin, err := PlatformOrigin(runtime.GOOS)
	if err != nil {
		return nil, err
	}
	adapter := OriginOptions{Origin: origin, BackendOrigin: prepared.Settings.BackendOrigin, Tenant: prepared.Settings.Tenant}
	for _, binding := range app.Bindings() {
		if binding == contracts.TenantDatabaseProviderBinding || binding == contracts.TenantDirectoryBinding {
			adapter.TenancyPresent = true
		}
	}
	if adapter.TenancyPresent {
		service, err := app.Make(contracts.TenantDirectoryBinding)
		if err != nil {
			return nil, errors.New("native requires the installed Tenancy directory capability")
		}
		adapter.Directory, _ = service.(contracts.TenantDirectory)
		configuration := app.MakeConfig()
		adapter.OrganisationMode = configuration.GetString("tenancy.organisation_mode")
		if id := configuration.GetInt("tenancy.default_organisation_id"); id > 0 {
			adapter.DefaultTenantID = uint(id)
		}
		adapter.LandlordHosts = configuration.GetStringSlice("tenancy.landlord_domains")
	}
	handler, err = NewOriginHandler(handler, adapter)
	if err != nil {
		return nil, err
	}
	return &Backend{Application: app, Handler: handler}, nil
}
