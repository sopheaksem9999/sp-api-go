// Package spapi is the Laravel for Go port of sopheak/sp-laravel-api.
package spapi

import (
	"context"

	"go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/routing"

	"github.com/sopheak/sp-api-go/crud"
	"github.com/sopheak/sp-api-go/handlers"
	"github.com/sopheak/sp-api-go/modules/bulk"
	"github.com/sopheak/sp-api-go/modules/rpc"
	"github.com/sopheak/sp-api-go/schema"
)

// Registry is the host's extension point (tables, triggers, hooks). Later tasks
// add to it.
type Registry struct {
	tables *schema.TableRegistry
	rpc    *rpc.Dispatcher
	err    error
}

func (r *Registry) note(err error) {
	if err != nil && r.err == nil {
		r.err = err
	}
}

// RegisterGlobalRPC exposes `/{rpc_prefix}/{name}`.
func (r *Registry) RegisterGlobalRPC(name string, h rpc.Handler, opts ...rpc.Option) {
	r.note(r.rpc.RegisterGlobal(name, h, opts...))
}

// RegisterTableRPC exposes `/{table}/{rpc_prefix}/{name}`.
func (r *Registry) RegisterTableRPC(table, name string, h rpc.Handler, opts ...rpc.Option) {
	r.note(r.rpc.RegisterTable(table, name, h, opts...))
}

// RegisterRecordRPC exposes `/{table}/{id}/{rpc_prefix}/{name}`; the handler
// gets the record, loaded within the caller's tenant.
func (r *Registry) RegisterRecordRPC(table, name string, h rpc.Handler, opts ...rpc.Option) {
	r.note(r.rpc.RegisterRecord(table, name, h, opts...))
}

// AuthorizeRPC sets the check behind rpc.Permissions: it reports whether actor
// holds one of the permissions. Without it, a function with permissions denies
// every call.
func (r *Registry) AuthorizeRPC(check func(ctx context.Context, actor string, permissions []string) bool) {
	r.rpc.Authorize = check
}

// RegisterTable exposes a table through the API. A duplicate or nameless table
// stops startup: Register returns the error.
func (r *Registry) RegisterTable(t *schema.TableSchema) {
	r.note(r.tables.RegisterTable(t))
}

// Package implements laravel.Package.
type Package struct {
	configure []func(*Registry)
	registry  Registry
	cfg       Config
	records   *crud.Service
}

// New builds the package. Each configure function runs on Register.
func New(configure ...func(*Registry)) *Package {
	return &Package{configure: configure}
}

// Config returns the settings read at Register.
func (p *Package) Config() Config { return p.cfg }

// Records returns the record service behind the table endpoints.
func (p *Package) Records() *crud.Service { return p.records }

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
	p.registry = Registry{tables: schema.NewRegistry(), rpc: rpc.NewDispatcher()}
	for _, fn := range p.configure {
		fn(&p.registry)
	}
	if p.registry.err != nil {
		return p.registry.err
	}

	p.records = crud.NewService(p.registry.tables, cfg.QueryOptions(), cfg.EnableTenantID)

	prefix := "/" + cfg.Prefix
	records, dispatcher := p.records, p.registry.rpc
	app.Services(p)
	app.Errors(webErrors(handlers.Renderer{Prefix: prefix, Skip: []string{"/mcp"}}))
	app.Bare(func(route *routing.Router, _ *config.Config) {
		api := route.Prefix(prefix).Middleware(handlers.Tenant(cfg.TenantHeader, cfg.EnableTenantID)).JSON()
		handlers.Reserved(api)
		handlers.CRUD{
			Service: records, RPCPrefix: cfg.RPCPrefix,
			Bulk:        &bulk.Service{Records: records, Max: cfg.BulkMax},
			BulkEnabled: cfg.BulkOperations, BulkBodyBytes: cfg.BulkBodyBytes,
			RPC: &rpc.Server{Dispatcher: dispatcher, Records: records},
		}.Routes(api)
	})
	return nil
}
