// Package spapi is the Laravel for Go port of sopheak/sp-laravel-api.
package spapi

import (
	"context"

	"go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/routing"

	"github.com/sopheak/sp-api-go/handlers"
)

// Registry is the host's extension point (tables, triggers, hooks). Later tasks
// add to it.
type Registry struct{}

// Package implements laravel.Package.
type Package struct {
	configure []func(*Registry)
	registry  Registry
	cfg       Config
}

// New builds the package. Each configure function runs on Register.
func New(configure ...func(*Registry)) *Package {
	return &Package{configure: configure}
}

// Config returns the settings read at Register.
func (p *Package) Config() Config { return p.cfg }

// From returns the package registered on the running application.
func From(ctx context.Context) *Package { return laravel.ServicesOf[*Package](ctx) }

// Register reads settings, validates them and wires routes and error rendering.
// It runs more than once on one value, so it assigns and never appends to its
// own state.
func (p *Package) Register(app *laravel.Registrar) error {
	cfg := ReadConfig(app.Env())
	if err := app.Env().Err(); err != nil {
		return err
	}
	if err := cfg.Validate(); err != nil {
		return err
	}
	p.cfg = cfg
	p.registry = Registry{}
	for _, fn := range p.configure {
		fn(&p.registry)
	}

	prefix := "/" + cfg.Prefix
	app.Services(p)
	app.Errors(webErrors(handlers.Renderer{Prefix: prefix, Skip: []string{"/mcp"}}))
	app.Bare(func(route *routing.Router, _ *config.Config) {
		api := route.Prefix(prefix).Middleware(handlers.Tenant(cfg.TenantHeader, cfg.EnableTenantID)).JSON()
		handlers.Reserved(api, cfg.RPCPrefix)
	})
	return nil
}
