// Package spapi is the Laravel for Go port of sopheak/sp-laravel-api.
package spapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"time"

	"go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/routing"
	"go.laravel.com/schedule"
	"go.laravel.com/web"

	"github.com/sopheaksem9999/sp-api-go/access"
	"github.com/sopheaksem9999/sp-api-go/commands"
	"github.com/sopheaksem9999/sp-api-go/crud"
	"github.com/sopheaksem9999/sp-api-go/events"
	"github.com/sopheaksem9999/sp-api-go/handlers"
	"github.com/sopheaksem9999/sp-api-go/migrations"
	"github.com/sopheaksem9999/sp-api-go/modules/attachments"
	"github.com/sopheaksem9999/sp-api-go/modules/audit"
	"github.com/sopheaksem9999/sp-api-go/modules/bulk"
	"github.com/sopheaksem9999/sp-api-go/modules/exporters"
	"github.com/sopheaksem9999/sp-api-go/modules/mcp"
	"github.com/sopheaksem9999/sp-api-go/modules/openapi"
	"github.com/sopheaksem9999/sp-api-go/modules/realtime"
	"github.com/sopheaksem9999/sp-api-go/modules/rpc"
	"github.com/sopheaksem9999/sp-api-go/modules/webhooks"
	"github.com/sopheaksem9999/sp-api-go/querycache"
	"github.com/sopheaksem9999/sp-api-go/schema"
	"github.com/sopheaksem9999/sp-api-go/triggers"
)

// Registry is the host's extension point (tables, triggers, hooks). Later tasks
// add to it.
type Registry struct {
	tables   *schema.TableRegistry
	rpc      *rpc.Dispatcher
	triggers *triggers.Registry

	authorizer access.Authorizer
	principals access.PrincipalSource
	attachment func(ctx context.Context, a attachments.RecordAccess) bool
	superAdmin func(context.Context, access.AuthenticatedPrincipal) bool
	builtin    bool
	mcpStdin   io.Reader

	err error
}

// RecordTrigger runs a trigger around the writes of a table, inside the write's
// transaction. Triggers of one table run in registration order.
func (r *Registry) RecordTrigger(table string, t triggers.RecordTrigger) {
	if table == "" || t == nil {
		r.note(errors.New("sp-api: RecordTrigger needs a table and a trigger"))
		return
	}
	r.triggers.Register(table, t)
}

// Authorizer sets who may do what (PHP `record.authorization`): it is asked
// whether the caller holds any of the permissions an action needs. Without one,
// and without BuiltinPermissions, every permissioned action is denied.
func (r *Registry) Authorizer(a access.Authorizer) { r.authorizer = a }

// BuiltinPermissions makes the sp_permissions / sp_roles tables the Authorizer
// (the same as SP_PERMISSIONS_ENABLED=true). A host Authorizer replaces it.
func (r *Registry) BuiltinPermissions() { r.builtin = true }

// Principals sets how the caller is found on a request. The default reads the id
// a middleware put on the context with crud.WithActor; access.FrameworkPrincipals
// reads Laravel for Go's auth guard. Any other auth module (sp-jwt-go included)
// plugs in here, from the host: the package never imports one.
func (r *Registry) Principals(s access.PrincipalSource) { r.principals = s }

// SuperAdmin names the callers that bypass permission checks and own-records
// scoping (PHP `permissions.super_admin_callback`).
func (r *Registry) SuperAdmin(fn func(ctx context.Context, p access.AuthenticatedPrincipal) bool) {
	r.superAdmin = fn
}

// AttachmentRecords sets the check on the record a file is linked to (PHP
// `attachments.access.record_authorizer`): it answers whether the actor may
// read, link or unlink the attachments of that record. Without it the record
// is only checked to exist (when SP_ATTACHMENTS_VALIDATE_RECORD_EXISTS is on).
func (r *Registry) AttachmentRecords(check func(ctx context.Context, a attachments.RecordAccess) bool) {
	r.attachment = check
}

// MCPStdin sets where `sp-api:mcp` reads its JSON-RPC lines from. The default is
// the process's standard input; Laravel for Go hands a command no reader for a
// piped stdin, so tests (and hosts that serve MCP over another stream) set one.
func (r *Registry) MCPStdin(in io.Reader) { r.mcpStdin = in }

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
	gate      *access.Gate
	perms     *access.PermissionService
	cache     *querycache.Service
	sinks     []sink
	files     *attachments.Core
	mcp       *mcp.Server
	bulk      *bulk.Service
}

// New builds the package. Each configure function runs on Register.
func New(configure ...func(*Registry)) *Package {
	return &Package{configure: configure}
}

// Config returns the settings read at Register.
func (p *Package) Config() Config { return p.cfg }

// Access returns the authorization pipeline of the table routes.
func (p *Package) Access() *access.Gate { return p.gate }

// Permissions returns the built-in permission service (also when the host's own
// Authorizer is in use, so its cache can be flushed).
func (p *Package) Permissions() *access.PermissionService { return p.perms }

// Attachments returns the attachments core (nil when SP_ATTACHMENTS_ENABLED is
// off): the same operations the HTTP functions run, for host code and MCP.
func (p *Package) Attachments() *attachments.Core { return p.files }

// CleanTempAttachments removes the expired temporary attachments of every
// tenant; the console command of Task 11 calls it.
func (p *Package) CleanTempAttachments(ctx context.Context, o attachments.CleanOptions) (attachments.CleanReport, error) {
	if p.files == nil {
		return attachments.CleanReport{}, errors.New("sp-api: the attachments module is disabled")
	}
	return p.files.CleanTemp(ctx, o)
}

// MCP returns the MCP server: the same tools the HTTP and stdio transports
// serve, for host code that mounts its own transport.
func (p *Package) MCP() *mcp.Server { return p.mcp }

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
	app.Migrations(migrations.For(cfg.MigrationSettings())...)
	p.registry = Registry{tables: schema.NewRegistry(), rpc: rpc.NewDispatcher(), triggers: triggers.NewRegistry()}
	for _, fn := range p.configure {
		fn(&p.registry)
	}
	if p.registry.err != nil {
		return p.registry.err
	}

	if err := p.registerBuiltinTables(cfg); err != nil {
		return err
	}
	var attach *attachments.Trigger
	if cfg.AttachmentsEnabled {
		attach = &attachments.Trigger{}
		p.registry.triggers.Register(attachments.Table, attach)
	}
	p.records = crud.NewService(p.registry.tables, cfg.QueryOptions(), cfg.EnableTenantID).WithTriggers(p.registry.triggers)
	p.files = nil
	if cfg.AttachmentsEnabled {
		set := cfg.Attachments
		if cfg.EnableTenantID {
			set.TenantColumn = cfg.TenantColumn
		}
		p.files = attachments.NewCore(p.records, set)
		p.records.WithReadHook(attachments.Table, p.files.ReadHook)
		p.files.APIPath, p.files.RPCPrefix, p.files.AppURL = "/"+cfg.Prefix, cfg.RPCPrefix, cfg.AppURL
		p.files.RecordAuthorizer = p.registry.attachment
		attach.Core = p.files
	}

	p.perms = access.NewPermissionService(time.Duration(cfg.PermissionsCacheTTL) * time.Second)
	p.perms.Configure(access.PermissionOptions{
		ModelType: cfg.PermissionModelType, TenantScoped: cfg.PermissionTenant, TenantColumn: cfg.TenantColumn,
		Tenant: func(ctx context.Context) string { id, _ := handlers.TenantID(ctx); return id },
	})
	authorizer := p.registry.authorizer
	if authorizer == nil && (cfg.PermissionsEnabled || p.registry.builtin) {
		authorizer = p.perms
	}
	p.gate = &access.Gate{
		Principals: p.registry.principals, Authorizer: authorizer, SuperAdmin: p.registry.superAdmin,
		Separator: cfg.PermissionSeparator, OwnPrefix: cfg.OwnRecordsPrefix, NoOwnRecords: cfg.OwnRecordsPrefix == "",
	}
	gate := p.gate
	if p.registry.rpc.Authorize == nil {
		p.registry.rpc.Authorize = func(ctx context.Context, _ string, permissions []string) bool {
			principal, ok := gate.Principal(ctx)
			if !ok {
				return false
			}
			if gate.SuperAdmin != nil && gate.SuperAdmin(ctx, principal) {
				return true
			}
			held, err := gate.HasAny(ctx, principal, permissions, "", access.Execute)
			if err != nil {
				logAuthorizeError(ctx, err)
				return false
			}
			return held
		}
	}
	p.sinks = nil
	p.cache = nil
	if cfg.CacheEnabled {
		p.cache = querycache.New(querycache.Options{Enabled: true, TTL: time.Duration(cfg.CacheTTL) * time.Second})
		p.sinks = append(p.sinks, p.cacheSink(p.cache))
	}
	if cfg.AuditEnabled {
		opts := audit.Options{
			ExcludedAttributes: cfg.AuditExcludedAttrs, ExcludedEvents: cfg.AuditExcludedEvents,
			DiffOnly: cfg.AuditDiffOnly, UUIDKeys: cfg.IDType == "uuid",
		}
		if cfg.EnableTenantID {
			opts.TenantColumn = cfg.TenantColumn
		}
		tenantColumn := ""
		if cfg.EnableTenantID {
			tenantColumn = cfg.TenantColumn
		}
		// PHP gates the three audit functions on the `manage-audit-logs` Gate
		// ability (AuditLogController::authorizeManageAuditLogs), which the
		// package's permission registrar answers as a permission of that name.
		const manageAuditLogs = "manage-audit-logs"
		fieldOpts := audit.FieldOptions{TenantColumn: tenantColumn, Excluded: cfg.AuditExcludedAttrs}
		for _, fn := range []struct {
			name     string
			handler  rpc.Handler
			segments []string
			desc     string
		}{
			{"stats", audit.StatsHandler(tenantColumn), nil, "Get audit statistics"},
			{"field-timeline", audit.TimelineHandler(fieldOpts), audit.Segments, "Get field timeline"},
			{"field-stats", audit.StatsFieldHandler(fieldOpts), audit.Segments, "Get field statistics"},
		} {
			if err := p.registry.rpc.RegisterTable(audit.Table, fn.name, fn.handler, rpc.Methods("GET"),
				rpc.Permissions(manageAuditLogs), rpc.Segments(fn.segments...), rpc.Describe(fn.desc)); err != nil {
				return err
			}
		}
		app.Jobs(audit.WriteJob{})
		p.sinks = append(p.sinks, sink{name: "audit", run: audit.NewSink(opts, p.registry.tables).Handle})
	}
	if cfg.WebhooksEnabled {
		opts := webhooks.Options{
			Queue: cfg.WebhooksQueue, MaxPayload: cfg.WebhooksMaxPayload, AllowPrivate: cfg.WebhooksAllowPrivate,
			TenantRate: cfg.WebhooksTenantRate, UUIDKeys: cfg.IDType == "uuid",
		}
		if cfg.EnableTenantID {
			opts.TenantColumn = cfg.TenantColumn
		}
		app.Jobs(webhooks.DeliverJob{})
		p.sinks = append(p.sinks, sink{name: "webhooks", run: webhooks.NewSink(opts, p.registry.tables).Handle})
	}
	if cfg.BroadcastEvents {
		p.sinks = append(p.sinks, sink{name: "realtime", run: realtime.NewSink(realtime.Options{Tables: cfg.BroadcastTables, Now: cfg.BroadcastNow}, p.registry.tables).Handle})
		app.Channels(realtime.ChannelAuth{
			Principals: p.registry.principals, Authorizer: authorizer, SuperAdmin: p.registry.superAdmin,
			Separator: cfg.PermissionSeparator, Tenancy: cfg.EnableTenantID, TenantHeader: cfg.TenantHeader,
		}.Channels)
	}
	app.Listeners(laravel.Listen(func(ctx context.Context, e events.RecordMutated) error {
		if access.IsPermissionTable(e.Table) {
			p.perms.Flush()
		}
		return p.onMutated(ctx, e)
	}))

	prefix := "/" + cfg.Prefix
	records, dispatcher := p.records, p.registry.rpc
	p.bulk = &bulk.Service{Records: records, Max: cfg.BulkMax}
	app.Jobs(BulkJob{})
	app.Services(p)
	app.Errors(webErrors(handlers.Renderer{Prefix: prefix, Skip: []string{"/mcp"}}))
	if cfg.DocsEnabled {
		docs := p.docs(cfg, dispatcher)
		app.Bare(func(route *routing.Router, _ *config.Config) {
			// No tenant middleware: the docs describe the API, they read no tenant data.
			docs.APIRoutes(route.Prefix(prefix).JSON())
			docs.WebRoutes(route)
		})
	}
	p.mcp = &mcp.Server{
		Settings: cfg.MCP, Records: records, Gate: gate, OwnerColumns: cfg.OwnerColumns, Files: p.files,
		Tenancy: cfg.EnableTenantID, RPCPrefix: cfg.RPCPrefix, APIPrefix: cfg.Prefix,
		TenantHeader: cfg.TenantHeader, DefaultPerPage: cfg.DefaultPerPage,
	}
	app.Commands(&mcp.Command{Server: p.mcp, Input: p.registry.mcpStdin})
	discovery := cfg.MCP.DataEnabled && cfg.MCP.OAuth.Enabled()
	if discovery {
		app.Middleware(func(m *laravel.Middleware) {
			m.Global.Prepend(p.mcp.ChallengeMiddleware(prefix+"/mcp", prefix+"/mcp/message"))
		})
	}
	p.registerCommands(app, cfg, dispatcher)
	app.Bare(func(route *routing.Router, _ *config.Config) {
		if discovery {
			metadata := p.mcp.MetadataHandler()
			route.Handle("GET "+mcp.ResourceMetadataPath, metadata)
			route.Handle("GET "+mcp.ResourceMetadataPath+"/{path...}", metadata)
		}
		api := route.Prefix(prefix).Middleware(handlers.Tenant(cfg.TenantHeader, cfg.EnableTenantID)).JSON()
		if p.files != nil {
			// The attachment URLs a generic read adds are absolute: they need the
			// request's root, as the module's own functions get it.
			api = api.Middleware(web.MiddlewareFunc(func(r *web.Request, next web.Next) *web.Response {
				return next(r.WithContext(attachments.WithRoot(r.Context(), r.Root())))
			}))
		}
		// The MCP endpoints answer JSON-RPC themselves, as standard handlers: the
		// framework neither parses their body nor re-renders their errors.
		if cfg.MCP.SchemaEnabled {
			api.Handle("POST /mcp/schema", p.mcp.SchemaHandler())
		} else {
			handlers.Disabled(api, "/mcp/schema")
		}
		if cfg.MCP.DataEnabled {
			// A data call needs a caller, not a tenant header: the executor refuses a
			// tenant-scoped table without one as JSON-RPC -32001.
			lenient := route.Prefix(prefix).Middleware(handlers.Tenant(cfg.TenantHeader, false)).JSON()
			lenient.Handle("POST /mcp", p.mcp.DataHandler())
			lenient.Handle("POST /mcp/message", p.mcp.DataHandler())
		} else {
			handlers.Disabled(api, "/mcp", "/mcp/message")
			api.Get("/mcp/sse", handlers.NotFound)
		}
		crudHandlers := handlers.CRUD{
			Service: records, RPCPrefix: cfg.RPCPrefix,
			Bulk:        p.bulk,
			BulkEnabled: cfg.BulkOperations, BulkBodyBytes: cfg.BulkBodyBytes, BulkAsync: dispatchBulk,
			RPC:    &rpc.Server{Dispatcher: dispatcher, Records: records},
			Access: gate, OwnerColumns: cfg.OwnerColumns,
			Cache: p.cache, Debug: cfg.Debug, DocsEnabled: cfg.DocsEnabled,
		}
		if p.files != nil {
			server := &attachments.Server{Core: p.files}
			crudHandlers.TableRPC = map[string]handlers.TableHook{attachments.Table: server.Hook}
			crudHandlers.UploadLimit = server.UploadLimit()
		}
		crudHandlers.Routes(api)
	})
	return nil
}

// openAPISource is what the OpenAPI document is generated from; server is
// servers[0].url when APP_URL is not set.
func (p *Package) openAPISource(cfg Config, dispatcher *rpc.Dispatcher, server string) openapi.Source {
	if cfg.AppURL != "" {
		server = cfg.AppURL
	}
	var documented map[string][]*rpc.Function
	if cfg.AttachmentsEnabled {
		documented = map[string][]*rpc.Function{
			attachments.Table: attachments.DocFunctions(cfg.Attachments.DirectUpload, cfg.Attachments.PreviewURLEnabled),
		}
	}
	return openapi.Source{Tables: p.registry.tables.List(), Dispatcher: dispatcher, TableFunctions: documented, Settings: openapi.Settings{
		AppName: cfg.AppName, ContactEmail: cfg.AppEmail, ServerURL: server,
		APIPrefix: cfg.Prefix, RPCPrefix: cfg.RPCPrefix,
		TenantEnabled: cfg.EnableTenantID, TenantHeader: cfg.TenantHeader, TenantColumn: cfg.TenantColumn,
		PerPageMax: cfg.PerPageMax, DefaultPerPage: cfg.DefaultPerPage, IDType: cfg.IDType,
		BulkOperations: cfg.BulkOperations, SkipTotalDefault: cfg.SkipTotalDefault,
		PaginationMode: "cursor", CursorColumn: "id", CursorComposite: cfg.CursorComposite,
		FilterDocumentationURL: cfg.FilterDocsURL,
	}}
}

// docs builds the documentation routes of the package.
func (p *Package) docs(cfg Config, dispatcher *rpc.Dispatcher) openapi.Docs {
	gate := p.gate
	return openapi.Docs{
		Private: cfg.DocsPrivate,
		Source: func(r *web.Request) openapi.Source {
			return p.openAPISource(cfg, dispatcher, r.Root())
		},
		Authenticated: func(r *web.Request) bool {
			_, ok := gate.Principal(r.Context())
			return ok
		},
		Login: openapi.Login{
			Endpoint: cfg.DocsLoginAPI, Email: cfg.DocsEmail, AppURL: cfg.AppURL,
			AllowPrivate: cfg.DocsLoginAllowsPrivate(),
		},
	}
}

// registerBuiltinTables serves the built-in tables of the enabled modules over
// the CRUD routes, as PHP merges them into record.tables. A table the host
// registered itself under the same name is left alone.
func (p *Package) registerBuiltinTables(cfg Config) error {
	var tables []*schema.TableSchema
	if cfg.PermissionsEnabled || p.registry.builtin {
		tenant := ""
		if cfg.EnableTenantID {
			tenant = cfg.TenantColumn
		}
		tables = append(tables, access.PermissionTables(tenant)...)
	}
	if cfg.AuditEnabled {
		tenant := ""
		if cfg.EnableTenantID {
			tenant = cfg.TenantColumn
		}
		tables = append(tables, audit.AuditTable(cfg.IDType, tenant))
	}
	if cfg.WebhooksEnabled {
		tenant := ""
		if cfg.EnableTenantID {
			tenant = cfg.TenantColumn
		}
		tables = append(tables, webhooks.Tables(cfg.IDType, tenant)...)
	}
	if cfg.AttachmentsEnabled {
		tenant := ""
		if cfg.EnableTenantID {
			tenant = cfg.TenantColumn
		}
		tables = append(tables, attachments.TablesWith(tenant, cfg.IDType == "uuid", cfg.Attachments.SoftDeletes)...)
	}
	for _, t := range tables {
		if _, taken := p.registry.tables.Get(t.Name()); taken {
			continue
		}
		if err := p.registry.tables.RegisterTable(t); err != nil {
			return err
		}
	}
	return nil
}

// registerCommands adds the console commands and schedules the cleanups.
func (p *Package) registerCommands(app *laravel.Registrar, cfg Config, dispatcher *rpc.Dispatcher) {
	names := make([]string, 0, len(migrations.All))
	for _, m := range migrations.For(cfg.MigrationSettings()) {
		names = append(names, m.Name)
	}
	env := &commands.Env{
		Settings: commands.Settings{
			Prefix: cfg.Prefix, TenantColumn: cfg.TenantColumn, TenantColumnType: cfg.TenantColumnType, IDType: cfg.IDType,
			Tenancy: cfg.EnableTenantID, Cache: cfg.CacheEnabled, Audit: cfg.AuditEnabled, AuditArchive: cfg.AuditArchive,
			Webhooks: cfg.WebhooksEnabled, Attachments: cfg.AttachmentsEnabled, Permissions: cfg.PermissionsEnabled || p.registry.builtin,
			Broadcast: cfg.BroadcastEvents, BroadcastTables: cfg.BroadcastTables,
			AuditRetentionDays: cfg.AuditRetentionDays, WebhooksRetentionDays: cfg.WebhooksRetentionDays,
			MCPSchema: cfg.MCP.SchemaEnabled, MCPData: cfg.MCP.DataEnabled,
		},
		Tables: func() []*schema.TableSchema { return p.registry.tables.List() },
		Spec: func() ([]byte, error) {
			return json.Marshal(openapi.Generate(p.openAPISource(cfg, dispatcher, "http://localhost")))
		},
		Export: exporters.Options{
			AppName: cfg.AppName, BaseURL: cfg.AppURL, APIPrefix: cfg.Prefix, LoginAPI: cfg.DocsLoginAPI,
		},
		OpenAPIOutput: "openapi-schema.json",
		Migrations:    names,
	}
	if p.cache != nil {
		env.CacheNamespace, env.CacheVersion = p.cache.Namespace, p.cache.Version
	}
	if p.files != nil {
		env.CleanTemp = p.CleanTempAttachments
	}
	app.Commands(commands.All(env)...)
	app.Schedule(func(_ context.Context, s *schedule.Schedule) { commands.Schedule(env, s) })
}
