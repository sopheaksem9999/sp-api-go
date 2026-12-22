package mcp

import (
	"context"
	"encoding/json"
	"maps"
	"strings"

	"github.com/sopheaksem9999/sp-api-go/handlers"
	"github.com/sopheaksem9999/sp-api-go/modules/mcp/protocol"
)

// grantedTenantsName is the read-only tool that returns the granted set.
const grantedTenantsName = "sp_api_list_granted_tenants"

// Tenant is one tenant a principal is granted. ID is what records are scoped by;
// Name and Aliases (a code, a slug) are what a caller may also select it by.
type Tenant struct {
	ID      string
	Name    string
	Aliases []string
}

// selectTenant is the granted tenant claimed names: an exact id first, else a
// name or alias (any case) that only one of them has. Nothing claimed picks the
// only one.
func selectTenant(granted []Tenant, claimed any) (Tenant, *protocol.Error) {
	var wanted string
	switch v := claimed.(type) {
	case nil:
	case string:
		wanted = strings.TrimSpace(v)
	case json.Number:
		wanted = v.String()
	default:
		return Tenant{}, rpcErr(protocol.Unauthenticated, "The tenantId argument must be a scalar value.")
	}
	if wanted == "" {
		if len(granted) == 1 {
			return granted[0], nil
		}
		return Tenant{}, tenantRefusal(granted, "Several tenants are granted to this caller.")
	}
	for _, t := range granted {
		if t.ID == wanted {
			return t, nil
		}
	}
	var named []Tenant
	for _, t := range granted {
		for _, name := range append([]string{t.Name}, t.Aliases...) {
			if strings.EqualFold(name, wanted) {
				named = append(named, t)
				break
			}
		}
	}
	if len(named) == 1 {
		return named[0], nil
	}
	return Tenant{}, tenantRefusal(granted, "The tenantId argument does not pick one granted tenant.")
}

func tenantRefusal(granted []Tenant, reason string) *protocol.Error {
	if len(granted) == 0 {
		return rpcErr(protocol.Unauthenticated, "No tenant is granted to this caller.")
	}
	choices := make([]string, len(granted))
	for i, t := range granted {
		choices[i] = t.Name + " (id: " + strings.Join(append([]string{t.ID}, t.Aliases...), ", ") + ")"
	}
	return rpcErr(protocol.Unauthenticated, reason+" Pass tenantId with one of: "+strings.Join(choices, "; ")+".")
}

// inTenant moves a call of a principal with a granted set onto the tenant its
// tenantId argument picks, and takes the argument out of args. The context
// carries it too: permissions and record hooks read the tenant from there.
// Without a set, nothing changes.
func (s *Server) inTenant(ctx context.Context, c caller, args map[string]any) (context.Context, caller, map[string]any, *protocol.Error) {
	if c.scopes == nil || c.scopes.Tenants == nil {
		return ctx, c, args, nil
	}
	t, err := selectTenant(c.scopes.Tenants, args["tenantId"])
	if err != nil {
		return ctx, c, args, err
	}
	args = maps.Clone(args)
	delete(args, "tenantId")
	c.tenant = t.ID
	return handlers.WithTenant(ctx, t.ID), c, args, nil
}

func grantedTenantsTool() tool {
	return tool{
		name: grantedTenantsName, title: "List granted tenants", action: "schema",
		description: "List the tenants this access is granted. Pass one as tenantId to the other tools.",
		input:       map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": false},
		output:      obj(map[string]any{"tenants": map[string]any{"type": "array", "items": map[string]any{"type": "object"}}}, "tenants"),
		annotations: map[string]any{"readOnlyHint": true, "openWorldHint": false},
	}
}

func listGrantedTenants(granted []Tenant) *toolResult {
	list := make([]any, len(granted))
	for i, t := range granted {
		list[i] = map[string]any{"id": t.ID, "name": t.Name, "aliases": append([]string{}, t.Aliases...)}
	}
	out := map[string]any{"tenants": list}
	return okResult(out, out)
}

// selectingTenant adds the tenantId argument of a granted set to every tool that
// touches data. The input schema is copied: the catalog shares its maps.
func selectingTenant(t tool, granted int) tool {
	if strings.HasPrefix(t.name, "sp_api_") && t.name != readPlanName {
		return t
	}
	need := "Optional: one tenant is granted."
	if granted > 1 {
		need = "Required: several tenants are granted."
	}
	input := maps.Clone(t.input)
	properties, _ := input["properties"].(map[string]any)
	properties = maps.Clone(properties)
	if properties == nil {
		properties = map[string]any{}
	}
	properties["tenantId"] = map[string]any{
		"type":        "string",
		"description": "The granted tenant this call runs in, by id, name or alias (see " + grantedTenantsName + "). " + need,
	}
	input["properties"] = properties
	t.input = input
	return t
}
