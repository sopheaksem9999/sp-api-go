// Command contractserver serves sp-api-go on loopback for the client SDK
// contract suites (projects/sp-nodejs/contract).
//
//	go run ./internal/testapp/contractserver --port 8080
//
// It listens on 127.0.0.1 only, keeps an in-memory SQLite database, seeds
// `customers` as projects/sp-nodejs/contract/seed/README.md asks, mounts the
// routes at /api (SP_API_PREFIX=api, so the base URL is http://127.0.0.1:8080/api)
// and treats any `Authorization: Bearer <token>` as the signed-in principal
// "contract". Then:
//
//	SP_CONTRACT_URL=http://127.0.0.1:8080/api SP_CONTRACT_TOKEN=any \
//	    pnpm --dir projects/sp-nodejs/sp-laravel-api-js vitest run test/core/core.contract.test.ts
//
// Test-only: it refuses to start when APP_ENV is production, and never binds a
// non-loopback address.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/web"

	spapi "github.com/sopheaksem9999/sp-api-go"
	"github.com/sopheaksem9999/sp-api-go/access"
	"github.com/sopheaksem9999/sp-api-go/crud"
	"github.com/sopheaksem9999/sp-api-go/schema"
)

// principal is the id every bearer caller gets.
const principal = "contract"

var seed = []struct {
	name  string
	total float64
}{
	{"Acme, Inc.", 250}, {"Globex", 50}, {"Initech", 120},
	{"Umbrella", 750}, {"Hooli", 499}, {"Stark", 1000},
}

func main() {
	if err := run(os.Args[1:], os.Environ()); err != nil {
		fmt.Fprintln(os.Stderr, "contractserver:", err)
		os.Exit(1)
	}
}

// refuseProduction stops the server on a production environment name.
func refuseProduction(appEnv string) error {
	switch strings.ToLower(strings.TrimSpace(appEnv)) {
	case "production", "prod":
		return errors.New("refusing to start: APP_ENV is production; this server accepts any bearer token")
	}
	return nil
}

// loopbackAddr is the only address the server binds.
func loopbackAddr(port int) (string, error) {
	if port < 1 || port > 65535 {
		return "", fmt.Errorf("invalid port %d", port)
	}
	return fmt.Sprintf("127.0.0.1:%d", port), nil
}

func run(args, environ []string) error {
	fs := flag.NewFlagSet("contractserver", flag.ContinueOnError)
	port := fs.Int("port", 8080, "port to listen on (127.0.0.1 only)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	vars := map[string]string{}
	for _, kv := range environ {
		if k, v, ok := strings.Cut(kv, "="); ok && (k == "APP_ENV" || strings.HasPrefix(k, "SP_")) {
			vars[k] = v
		}
	}
	if err := refuseProduction(vars["APP_ENV"]); err != nil {
		return err
	}
	addr, err := loopbackAddr(*port)
	if err != nil {
		return err
	}
	// the audit, webhook and realtime modules are on, so test/audit, test/webhooks
	// and test/realtime have tables to talk to
	for k, v := range map[string]string{
		"APP_ENV": "local", "DATABASE_URL": "sqlite::memory:", "SP_API_PREFIX": "api",
		"SP_LARAVEL_API_AUDIT_LOG_ENABLED": "true", "SP_LARAVEL_API_WEBHOOKS_ENABLED": "true", "SP_BROADCAST_EVENTS": "true",
		// the attachments module is on with its default (direct upload off); files go to a
		// throwaway directory, signed tokens use a throwaway key
		"SP_ATTACHMENTS_ENABLED": "true", "APP_KEY": "base64:Y29udHJhY3RzZXJ2ZXItdGhyb3dhd2F5LWtleS0zMmI=",
	} {
		if _, set := vars[k]; !set || k == "DATABASE_URL" {
			vars[k] = v
		}
	}

	// no queue worker runs here: jobs (audit rows, webhook deliveries, broadcasts)
	// run inline, and broadcasts go to the log driver
	vars["QUEUE_CONNECTION"], vars["BROADCAST_CONNECTION"] = "sync", "log"
	app, pkg, err := build(config.NewEnv(vars))
	if err != nil {
		return err
	}
	defer app.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := setup(app.Context(ctx), pkg); err != nil {
		return err
	}
	fmt.Printf("listening on http://%s (routes under /%s)\n", addr, pkg.Config().Prefix)
	return app.Serve(ctx, addr)
}

// Customers is the table the core contract tests use.
func customers() *schema.TableSchema {
	return schema.NewTable("customers").Column("name", schema.TypeText).Column("total", schema.TypeNumber).Required("name")
}

func build(env *config.Env) (*laravel.App, *spapi.Package, error) {
	pkg := spapi.New(func(r *spapi.Registry) {
		r.RegisterTable(customers())
		// A permissive test authorizer: the harness signs any bearer token in as
		// the principal "contract", and that principal may do everything. A guest
		// still gets 401 on the authenticated tables.
		r.Authorizer(access.AllowAll)
		// serve sp_permissions / sp_roles over the CRUD routes (the permissions module)
		r.BuiltinPermissions()
	})
	app, err := laravel.New(laravel.Options{
		Env: env, Drivers: []db.Driver{sqlite.Driver}, Packages: []laravel.Package{pkg},
		Configure: func(cfg *config.Config, _ *config.Env) {
			// the module's two disks live in a temp directory that dies with the process
			dir, derr := os.MkdirTemp("", "contractserver-files-")
			if derr != nil {
				panic(derr)
			}
			cfg.Filesystems.Disks = map[string]config.Disk{
				"local":  config.LocalDisk{Root: dir + "/local"},
				"public": config.LocalDisk{Root: dir + "/public", Mount: "/storage", Public: true},
			}
		},
		Middleware: func(m *laravel.Middleware, _ *config.Config) { m.Global.Append(bearer) },
	})
	return app, pkg, err
}

// bearer is the harness's authentication: any non-empty bearer token is the
// principal. A request without one stays a guest.
var bearer = web.MiddlewareFunc(func(r *web.Request, next web.Next) *web.Response {
	if h := r.Header.Get("Authorization"); len(h) > 7 && strings.EqualFold(h[:7], "Bearer ") && strings.TrimSpace(h[7:]) != "" {
		r = r.WithContext(crud.WithActor(r.Context(), principal))
	}
	return next(r)
})

func setup(ctx context.Context, pkg *spapi.Package) error {
	if _, err := db.From(ctx).Exec(ctx, `create table customers (id integer primary key autoincrement, name text not null, total double precision)`); err != nil {
		return err
	}
	for _, ddl := range append(append([]string{}, permissionDDL...), moduleDDL...) {
		if _, err := db.From(ctx).Exec(ctx, ddl); err != nil {
			return err
		}
	}
	perms, _ := pkg.Tables().Get("sp_permissions")
	for _, name := range []string{"view:customer", "create:customer", "update:customer", "delete:customer"} {
		group, _, _ := strings.Cut(name, ":")
		if _, err := pkg.Records().Create(ctx, perms, crud.Caller{ActorID: principal}, map[string]any{"name": name, "group": group, "guard_name": "api"}); err != nil {
			return fmt.Errorf("seed permission %q: %w", name, err)
		}
	}
	t, _ := pkg.Tables().Get("customers")
	for _, row := range seed {
		if _, err := pkg.Records().Create(ctx, t, crud.Caller{ActorID: principal}, map[string]any{"name": row.name, "total": row.total}); err != nil {
			return fmt.Errorf("seed %q: %w", row.name, err)
		}
	}
	return nil
}

// permissionDDL is the built-in permission tables (PHP migration layout).
var permissionDDL = []string{
	`create table sp_permissions (id integer primary key autoincrement, name varchar(191) not null unique, "group" varchar(255), guard_name varchar(255) not null, description text, created_at timestamp, updated_at timestamp)`,
	`create table sp_roles (id integer primary key autoincrement, name varchar(255) not null, "key" varchar(191) unique, guard_name varchar(255), description text, is_system boolean default false, is_master boolean default false, is_default boolean default false, created_at timestamp, updated_at timestamp)`,
	`create table sp_role_permissions (id integer primary key autoincrement, role_id bigint not null, permission_id bigint not null, created_at timestamp, updated_at timestamp)`,
	`create table sp_model_has_roles (id integer primary key autoincrement, model_type varchar(191) not null, model_id varchar(191) not null, role_id bigint not null, created_at timestamp, updated_at timestamp)`,
	`create table sp_model_permissions (id integer primary key autoincrement, model_type varchar(191) not null, model_id varchar(191) not null, permission_id bigint not null, created_at timestamp, updated_at timestamp)`,
}

// moduleDDL is the audit, webhook and attachment tables (PHP migration layout).
var moduleDDL = []string{
	`create table sp_attachments (id integer primary key autoincrement, folder_id varchar(255), title varchar(255), caption text, disk varchar(255) not null, path varchar(255) not null, filename varchar(255) not null, mime_type varchar(255) not null, size bigint not null, visibility varchar(255) not null default 'private', temp_timeout timestamp, created_at timestamp, updated_at timestamp)`,
	`create table sp_attachment_folders (id integer primary key autoincrement, name varchar(255) not null, parent_id varchar(255), scope varchar(255) not null default 'internal', visibility varchar(255) not null default 'private', owner_type varchar(255), owner_id varchar(255), metadata text, created_at timestamp, updated_at timestamp)`,
	`create table sp_attachment_links (id integer primary key autoincrement, attachment_id varchar(255) not null, record_id varchar(255) not null, record_type varchar(255) not null, collection_name varchar(255), created_at timestamp, updated_at timestamp)`,
	`create table sp_audit_logs (id integer primary key autoincrement, entity_name varchar(255), entity_type varchar(255), entity_id varchar(255), user_id varchar(255), event varchar(255), title varchar(255), subject varchar(255), recap text, old_data text, new_data text, metadata text, ip_address varchar(255), user_agent varchar(255), request_id varchar(255), created_at timestamp, updated_at timestamp)`,
	`create table sp_webhook_endpoints (id integer primary key autoincrement, name varchar(255) not null, url varchar(255) not null, secret varchar(255) not null, is_active boolean not null default true, created_at timestamp, updated_at timestamp)`,
	`create table sp_webhook_subscriptions (id integer primary key autoincrement, endpoint_id varchar(255) not null, table_name varchar(255) not null, event varchar(255) not null, created_at timestamp, updated_at timestamp)`,
	`create table sp_webhook_deliveries (id integer primary key autoincrement, endpoint_id varchar(255) not null, event varchar(255) not null, payload text not null, response_status integer, response_body text, status varchar(255) not null, created_at timestamp, updated_at timestamp)`,
}
