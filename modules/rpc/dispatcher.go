// Package rpc is the registry and HTTP serving of host functions: global
// (`/{rpc}/{fn}`), table (`/{table}/{rpc}/{fn}`) and record
// (`/{table}/{id}/{rpc}/{fn}`) RPC.
package rpc

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"

	"github.com/sopheaksem9999/sp-api-go/crud"
)

// Scope says what a function is attached to.
type Scope int

const (
	Global Scope = iota
	Table
	Record
)

// Handler runs a function. A returned value becomes `data` of the success
// envelope; a returned *web.Response is sent as is (downloads, custom status);
// an *envelope.Error renders as its own envelope; any other error is a 500 with
// a generic body (the details go to the server log only).
type Handler func(c *Context) (any, error)

// Context is everything a handler gets about its call.
type Context struct {
	// Function is the name as requested.
	Function string
	// Table and ID are set for table and record scope; ID only for record scope.
	Table string
	ID    string
	// Record is the row of a record-scoped call, loaded within the caller's
	// tenant, hidden columns and deleted_at removed.
	Record map[string]any
	Method string
	// Query is the query string; Body is the decoded JSON body (nil when the
	// request has none, or is not JSON).
	Query url.Values
	Body  any

	ctx     context.Context
	records *crud.Service
	tenant  string
	actor   string
	params  map[string]string
	own     *crud.OwnerScope
}

// NewContext builds the handler's context. The HTTP layer calls it; tests may too.
func NewContext(ctx context.Context, records *crud.Service, tenant, actor string, params map[string]string) *Context {
	return &Context{ctx: ctx, records: records, tenant: tenant, actor: actor, params: params}
}

// Context is the request context: it carries the transaction when the call
// runs inside one.
func (c *Context) Context() context.Context { return c.ctx }

// Records is the record service, for reads and writes from the handler.
func (c *Context) Records() *crud.Service { return c.records }

// TenantID is the tenant of the call, from the tenant header only; a body field
// is never consulted.
func (c *Context) TenantID() string { return c.tenant }

// ActorID is the authenticated principal, "" for a guest. A client header such
// as X-Actor-Id is never consulted.
func (c *Context) ActorID() string { return c.actor }

// Caller is the tenant and actor as the record service takes them.
func (c *Context) Caller() crud.Caller {
	return crud.Caller{TenantID: c.tenant, ActorID: c.actor, Own: c.own}
}

// Params holds the values a `{param}` function name bound.
func (c *Context) Params() map[string]string { return c.params }

// Function is one registered function.
type Function struct {
	Name        string
	Handler     Handler
	Methods     []string // upper case; default GET, POST, PUT, PATCH, DELETE
	Public      bool
	Permissions []string // any one of them; the call then always needs a principal
	Description string
	// Segments names the extra path segments after the function name
	// (`field-timeline/{entityType}/{entityId}/{field}`): the call must carry
	// exactly that many, bound by name into Context.Params.
	Segments []string
	// Title is the display name (PHP `name`); it falls back to Description, then
	// to a humanized function name.
	Title string
	// QuerySchema, PayloadSchema and ResponseSchema are OpenAPI schema objects
	// (PHP querySchema / payloadSchema / responseSchema) for the document.
	QuerySchema, PayloadSchema, ResponseSchema map[string]any

	param string // the parameter name when Name is `{param}`
}

// DefaultMethods are the verbs a function accepts unless narrowed.
var DefaultMethods = []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete}

// OpenToGuests reports whether an unauthenticated caller may run the function:
// public, and without permissions.
func (f *Function) OpenToGuests() bool { return f.Public && len(f.Permissions) == 0 }

// Allows reports whether the function serves method.
func (f *Function) Allows(method string) bool { return slices.Contains(f.Methods, method) }

// Option configures a function at registration.
type Option func(*Function)

// Methods narrows the accepted HTTP methods.
func Methods(methods ...string) Option {
	return func(f *Function) {
		f.Methods = nil
		for _, m := range methods {
			f.Methods = append(f.Methods, strings.ToUpper(m))
		}
	}
}

// Public lets guests call the function. Functions are not public by default.
func Public() Option { return func(f *Function) { f.Public = true } }

// Permissions names the permissions of which the caller needs one (PHP
// pmsName). They are checked by Dispatcher.Authorize; a function with
// permissions and no Authorize hook denies every call.
func Permissions(names ...string) Option {
	return func(f *Function) {
		for _, n := range names {
			if n = strings.TrimSpace(n); n != "" {
				f.Permissions = append(f.Permissions, n)
			}
		}
	}
}

// Segments declares the extra path parameters that follow the function name.
func Segments(names ...string) Option { return func(f *Function) { f.Segments = names } }

// Title sets the display name shown in the API document.
func Title(name string) Option { return func(f *Function) { f.Title = name } }

// QuerySchema documents the query parameters of a GET function.
func QuerySchema(schema map[string]any) Option { return func(f *Function) { f.QuerySchema = schema } }

// PayloadSchema documents the JSON body of a POST, PUT or PATCH function.
func PayloadSchema(schema map[string]any) Option {
	return func(f *Function) { f.PayloadSchema = schema }
}

// ResponseSchema documents the `200` response of a function.
func ResponseSchema(schema map[string]any) Option {
	return func(f *Function) { f.ResponseSchema = schema }
}

// Describe documents the function.
func Describe(text string) Option { return func(f *Function) { f.Description = text } }

// Dispatcher holds the registered functions. Register while the package starts;
// lookups are read-only afterwards.
type Dispatcher struct {
	// Authorize decides whether actor holds one of permissions. Nil denies.
	Authorize func(ctx context.Context, actor string, permissions []string) bool

	mu     sync.RWMutex
	global map[string][]*Function
	table  map[string]map[string][]*Function // keyed by table
	record map[string]map[string][]*Function
}

// NewDispatcher returns an empty dispatcher.
func NewDispatcher() *Dispatcher {
	return &Dispatcher{global: map[string][]*Function{}, table: map[string]map[string][]*Function{}, record: map[string]map[string][]*Function{}}
}

func newFunction(name string, h Handler, opts []Option) (*Function, error) {
	name = strings.TrimSpace(name)
	if name == "" || strings.Contains(name, "/") {
		return nil, fmt.Errorf("sp-api: rpc function name %q must be one non-empty path segment", name)
	}
	if h == nil {
		return nil, fmt.Errorf("sp-api: rpc function %q has no handler", name)
	}
	f := &Function{Name: name, Handler: h, Methods: slices.Clone(DefaultMethods)}
	if strings.HasPrefix(name, "{") && strings.HasSuffix(name, "}") && len(name) > 2 {
		f.param = name[1 : len(name)-1]
	}
	for _, o := range opts {
		o(f)
	}
	return f, nil
}

func put(m map[string][]*Function, f *Function) error {
	for _, existing := range m[f.Name] {
		if existing.Name == f.Name {
			return fmt.Errorf("sp-api: rpc function %q is registered twice", f.Name)
		}
	}
	m[f.Name] = append(m[f.Name], f)
	return nil
}

// RegisterGlobal registers `/{rpc}/{name}`. A name such as `{code}` matches any
// one segment no exact name takes, and binds it as a parameter.
func (d *Dispatcher) RegisterGlobal(name string, h Handler, opts ...Option) error {
	f, err := newFunction(name, h, opts)
	if err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return put(d.global, f)
}

// RegisterTable registers `/{table}/{rpc}/{name}`.
func (d *Dispatcher) RegisterTable(table, name string, h Handler, opts ...Option) error {
	return d.scoped(d.table, table, name, h, opts)
}

// RegisterRecord registers `/{table}/{id}/{rpc}/{name}`.
func (d *Dispatcher) RegisterRecord(table, name string, h Handler, opts ...Option) error {
	return d.scoped(d.record, table, name, h, opts)
}

func (d *Dispatcher) scoped(into map[string]map[string][]*Function, table, name string, h Handler, opts []Option) error {
	if strings.TrimSpace(table) == "" {
		return errors.New("sp-api: rpc function registered without a table")
	}
	f, err := newFunction(name, h, opts)
	if err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if into[table] == nil {
		into[table] = map[string][]*Function{}
	}
	return put(into[table], f)
}

// Lookup finds the function: the exact name first, then the first `{param}`
// name registered. params is nil for an exact match.
func (d *Dispatcher) Lookup(scope Scope, table, name string) (*Function, map[string]string) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	var m map[string][]*Function
	switch scope {
	case Global:
		m = d.global
	case Table:
		m = d.table[table]
	default:
		m = d.record[table]
	}
	if fs := m[name]; len(fs) > 0 {
		return fs[0], nil
	}
	var pattern *Function
	for _, fs := range m {
		for _, f := range fs {
			if f.param != "" && (pattern == nil || f.Name < pattern.Name) {
				pattern = f
			}
		}
	}
	if pattern != nil {
		return pattern, map[string]string{pattern.param: name}
	}
	return nil, nil
}

// Can reports whether actor holds one of the function's permissions.
func (d *Dispatcher) Can(ctx context.Context, actor string, f *Function) bool {
	if len(f.Permissions) == 0 {
		return true
	}
	return actor != "" && d.Authorize != nil && d.Authorize(ctx, actor, f.Permissions)
}

// Functions lists the functions of one scope for documentation, ordered by
// name. table is ignored for Global.
func (d *Dispatcher) Functions(scope Scope, table string) []*Function {
	d.mu.RLock()
	defer d.mu.RUnlock()
	var m map[string][]*Function
	switch scope {
	case Global:
		m = d.global
	case Table:
		m = d.table[table]
	default:
		m = d.record[table]
	}
	var out []*Function
	for _, fs := range m {
		out = append(out, fs...)
	}
	slices.SortFunc(out, func(a, b *Function) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// TablesWithFunctions lists the tables that have functions of a scope, ordered.
func (d *Dispatcher) TablesWithFunctions(scope Scope) []string {
	d.mu.RLock()
	defer d.mu.RUnlock()
	m := d.table
	if scope == Record {
		m = d.record
	}
	out := make([]string, 0, len(m))
	for t := range m {
		out = append(out, t)
	}
	slices.Sort(out)
	return out
}
