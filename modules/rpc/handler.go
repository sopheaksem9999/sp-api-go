package rpc

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"go.laravel.com/web"

	"github.com/sopheaksem9999/sp-api-go/crud"
	"github.com/sopheaksem9999/sp-api-go/envelope"
	"github.com/sopheaksem9999/sp-api-go/schema"
)

// Server serves RPC calls: it owns the order of the checks, the HTTP layer
// owns the path, the tenant and the body.
type Server struct {
	Dispatcher *Dispatcher
	Records    *crud.Service
}

// Call is one request, resolved by the HTTP layer.
type Call struct {
	Request  *web.Request
	Scope    Scope
	Table    string
	ID       string
	Function string
	// Extra are the path segments after the function name.
	Extra  []string
	Tenant string
	Actor  string
	// Own restricts a record-scoped call to the caller's own rows (viewOwn).
	Own *crud.OwnerScope
	// Body decodes the JSON body; it is called only when the function runs.
	Body func() (any, *envelope.Error, error)
}

func unauthenticated() *envelope.Error {
	return envelope.NewError(http.StatusUnauthorized, envelope.InvalidAccess, "Authentication required")
}

// Serve runs the call. The order is the contract:
//
//  1. a caller without a principal gets 401 / 10002 unless the call names a
//     public function that needs no permission on an existing table (or a
//     public global function), so unknown tables, unknown functions and
//     protected functions look the same to a guest;
//  2. the table resolves (404), then the function (404 / 10009);
//  3. permissions (403 / 10008), then the method (405 with Allow);
//  4. a record scope loads the record within the tenant (404);
//  5. the handler runs.
func (s *Server) Serve(call Call) (res *web.Response, err error) {
	r := call.Request
	ctx := r.Context()
	fn, params := s.Dispatcher.Lookup(call.Scope, call.Table, call.Function)
	if fn != nil {
		// A function with declared segments serves exactly that many, every
		// other function none: `stats/x/y` and a bare `field-timeline` are 404.
		if len(call.Extra) != len(fn.Segments) || (len(call.Extra) > 0 && params != nil) {
			fn, params = nil, nil
		} else if len(fn.Segments) > 0 {
			params = map[string]string{}
			for i, name := range fn.Segments {
				params[name] = call.Extra[i]
			}
		}
	}

	var t *schema.TableSchema
	if call.Scope != Global {
		t, _ = s.Records.Tables().Get(call.Table)
	}
	guestOK := fn != nil && fn.OpenToGuests() && (call.Scope == Global || t != nil)
	if call.Actor == "" && !guestOK {
		return envelope.Failure(r, unauthenticated()), nil
	}
	if call.Scope != Global && t == nil {
		return envelope.Failure(r, envelope.NewError(http.StatusNotFound, envelope.ResourceNotFound,
			fmt.Sprintf("Dynamic Table [%s] not found.", call.Table))), nil
	}
	if fn == nil {
		msg := fmt.Sprintf("Function '%s' not found", call.Function)
		if call.Scope != Global {
			msg += fmt.Sprintf(" for table '%s'", call.Table)
		}
		return envelope.Failure(r, envelope.NewError(http.StatusNotFound, envelope.ResourceNotFound, msg)), nil
	}
	if !s.Dispatcher.Can(ctx, call.Actor, fn) {
		return envelope.Failure(r, envelope.NewError(http.StatusForbidden, envelope.PermissionDenied, "Permission denied")), nil
	}
	if !fn.Allows(r.Method) {
		e := envelope.NewError(http.StatusMethodNotAllowed, envelope.GeneralError, "Method not allowed")
		e.Allow = strings.Join(fn.Methods, ", ")
		return envelope.Failure(r, e), nil
	}

	caller := crud.Caller{TenantID: call.Tenant, ActorID: call.Actor, Own: call.Own}
	c := NewContext(ctx, s.Records, call.Tenant, call.Actor, params)
	c.own = call.Own
	c.Function, c.Table, c.ID, c.Method, c.Query = call.Function, call.Table, call.ID, r.Method, r.URL.Query()
	if c.Query == nil {
		c.Query = url.Values{}
	}
	if call.Scope == Record {
		row, rerr := s.Records.Show(ctx, t, caller, call.ID, nil)
		if rerr != nil {
			return nil, rerr
		}
		c.Record = row
	}
	if call.Body != nil {
		body, verr, berr := call.Body()
		if berr != nil {
			return nil, berr
		}
		if verr != nil {
			return envelope.Failure(r, verr), nil
		}
		c.Body = body
	}
	return invoke(ctx, r, fn, c)
}

func invoke(_ context.Context, r *web.Request, fn *Function, c *Context) (*web.Response, error) {
	out, err := fn.Handler(c)
	if err != nil {
		return nil, err
	}
	if res, ok := out.(*web.Response); ok {
		return res, nil
	}
	return envelope.OK(r, http.StatusOK, out, nil), nil
}
