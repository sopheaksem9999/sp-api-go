package realtime

import (
	"context"
	"strings"

	"go.laravel.com/routing"
	"go.laravel.com/web"

	"github.com/sopheaksem9999/sp-api-go/access"
)

// ChannelAuth decides who may subscribe to `private-tenant.{id}`. Only a
// caller the host's auth middleware identified, whose own tenant (the tenant
// header of the auth request) is the channel's tenant, and whom the Authorizer
// lets read realtime events, is allowed. The header alone is never enough: it
// only names the tenant the caller claims, the Authorizer says whether they
// may.
type ChannelAuth struct {
	Principals access.PrincipalSource
	Authorizer access.Authorizer
	SuperAdmin func(ctx context.Context, p access.AuthenticatedPrincipal) bool
	// Separator is the permission separator ("view:realtime").
	Separator string
	// Tenancy is SP_ENABLE_TENANT_ID. Without it every event goes to
	// `tenant.global`, which is the only channel then offered.
	Tenancy bool
	// TenantHeader is the header naming the caller's tenant.
	TenantHeader string
}

// Allow answers one subscription: channelTenant is the {tenant} of the channel
// name and callerTenant the tenant the caller is working in.
func (a ChannelAuth) Allow(ctx context.Context, channelTenant, callerTenant string) (bool, error) {
	if a.Tenancy {
		if !SafeTenant(channelTenant) || channelTenant != callerTenant {
			return false, nil
		}
	} else if channelTenant != GlobalTenant {
		return false, nil
	}
	gate := access.Gate{Principals: a.Principals, Authorizer: a.Authorizer, SuperAdmin: a.SuperAdmin, Separator: a.Separator}
	decision, err := gate.Decide(ctx, access.TableRules{
		Table: "realtime", PmsNames: []string{"realtime"}, AuthRead: true,
	}, access.View)
	if err != nil {
		return false, err
	}
	return decision == access.Allowed, nil
}

// Channels registers the subscription callback with the framework's channel
// router.
func (a ChannelAuth) Channels(c *routing.Channels) {
	header := a.TenantHeader
	if header == "" {
		header = "X-Tenant-ID"
	}
	c.PrivateRequest("tenant.{tenant}", func(r *web.Request) (bool, error) {
		caller := strings.TrimSpace(r.Header.Get(header))
		return a.Allow(r.Context(), r.PathValue("tenant"), caller)
	})
}
