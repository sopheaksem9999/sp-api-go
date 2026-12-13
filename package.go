// Package spapi is the Laravel for Go port of sopheak/sp-laravel-api.
package spapi

import (
	"context"

	"go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/routing"

	"github.com/sopheak/sp-api-go/handlers"
	"github.com/sopheak/sp-api-go/schema"
)

// Registry is the host's extension point (tables, triggers, hooks). Later tasks
// add to it.
type Registry struct {
	tables *schema.TableRegistry
	err    error
}

// RegisterTable exposes a table through the API. A duplicate or nameless table
// stops startup: Register returns the error.
func (r *Registry) RegisterTable(t *schema.TableSchema) {
	if err := r.tables.RegisterTable(t); err != nil && r.err == nil {
		r.err = err
	}
}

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

// Tables returns the tables registered by the host at Register.
func (p *Package) Tables() *schema.TableRegistry { return p.registry.tables }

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
	p.registry = Registry{tables: schema.NewRegistry()}
	for _, fn := range p.configure {
		fn(&p.registry)
	}
	if p.registry.err != nil {
		return p.registry.err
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
