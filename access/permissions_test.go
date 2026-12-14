package access_test

import (
	"context"
	"errors"
	"testing"

	"go.laravel.com/auth"

	"github.com/sopheaksem9999/sp-api-go/access"
)

type grants map[string][]string

func (g grants) Allows(_ context.Context, p access.AuthenticatedPrincipal, c access.Check) (bool, error) {
	for _, want := range c.Permissions {
		for _, have := range g[p.ID()] {
			if want == have {
				return true, nil
			}
		}
	}
	return false, nil
}

func gate(a access.Authorizer, actor string) *access.Gate {
	return &access.Gate{
		Principals: access.PrincipalFunc(func(context.Context) (access.AuthenticatedPrincipal, bool) {
			if actor == "" {
				return nil, false
			}
			return access.NewPrincipal(actor), true
		}),
		Authorizer: a,
	}
}

func rules(pms ...string) access.TableRules {
	return access.TableRules{Table: "invoices", PmsNames: pms, AuthRead: true, AuthWrite: true}
}

func decide(t *testing.T, g *access.Gate, r access.TableRules, a access.Action) access.Decision {
	t.Helper()
	d, err := g.Decide(context.Background(), r, a)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestGuestIsUnauthenticatedBeforeAnyPermissionCheck(t *testing.T) {
	g := gate(grants{"1": {"view:invoice"}}, "")
	for _, a := range []access.Action{access.View, access.Create, access.Update, access.Delete, access.Restore, access.ForceDelete} {
		if d := decide(t, g, rules("invoice"), a); d != access.Unauthenticated {
			t.Fatalf("%s: guest = %v, want Unauthenticated", a, d)
		}
	}
}

func TestAuthReadAndAuthWriteFlagsMakeActionsPublic(t *testing.T) {
	g := gate(grants{}, "")
	readPublic := rules("invoice")
	readPublic.AuthRead = false
	if d := decide(t, g, readPublic, access.View); d != access.Allowed {
		t.Fatalf("public read = %v", d)
	}
	if d := decide(t, g, readPublic, access.Create); d != access.Unauthenticated {
		t.Fatalf("write on a read-public table = %v, want Unauthenticated", d)
	}
	writePublic := rules("invoice")
	writePublic.AuthWrite = false
	for _, a := range []access.Action{access.Create, access.Update, access.Delete, access.Restore, access.ForceDelete} {
		if d := decide(t, g, writePublic, a); d != access.Allowed {
			t.Fatalf("public write %s = %v", a, d)
		}
	}
	if d := decide(t, g, writePublic, access.View); d != access.Unauthenticated {
		t.Fatalf("read on a write-public table = %v", d)
	}
}

func TestPermissionNamesFollowPmsNameAndSeparator(t *testing.T) {
	var asked []string
	spy := access.AuthorizerFunc(func(_ context.Context, _ access.AuthenticatedPrincipal, c access.Check) (bool, error) {
		asked = append(asked, string(c.Action)+"="+join(c.Permissions))
		return false, nil
	})
	g := gate(spy, "1")
	r := rules("invoice", "bill")
	for _, a := range []access.Action{access.View, access.Create, access.Update, access.Delete, access.Restore, access.ForceDelete} {
		if d := decide(t, g, r, a); d != access.Forbidden {
			t.Fatalf("%s = %v, want Forbidden", a, d)
		}
	}
	want := []string{
		"read=view:invoice,view:bill", "create=create:invoice,create:bill", "update=update:invoice,update:bill",
		"delete=delete:invoice,delete:bill", "restore=restore:invoice,restore:bill", "force_delete=force_delete:invoice,force_delete:bill",
	}
	if join(asked) != join(want) {
		t.Fatalf("asked %v\nwant %v", asked, want)
	}
}

func join(s []string) string {
	out := ""
	for i, v := range s {
		if i > 0 {
			out += ","
		}
		out += v
	}
	return out
}

func TestPerTablePermissionOverrideWins(t *testing.T) {
	g := gate(grants{"1": {"export_invoices"}}, "1")
	r := rules("invoice")
	r.Permissions = map[access.Action][]string{access.View: {"export_invoices"}}
	if d := decide(t, g, r, access.View); d != access.Allowed {
		t.Fatalf("override read = %v", d)
	}
	if d := decide(t, g, r, access.Create); d != access.Forbidden {
		t.Fatalf("create without override uses create:invoice, got %v", d)
	}
}

func TestTableWithoutPmsNameNeedsOnlyAuthentication(t *testing.T) {
	g := gate(grants{}, "1")
	if d := decide(t, g, rules(), access.Delete); d != access.Allowed {
		t.Fatalf("no pmsName, authenticated = %v", d)
	}
	if d := decide(t, gate(grants{}, ""), rules(), access.Delete); d != access.Unauthenticated {
		t.Fatalf("no pmsName, guest = %v", d)
	}
}

func TestNoAuthorizerDeniesPermissionedTables(t *testing.T) {
	g := gate(nil, "1")
	if d := decide(t, g, rules("invoice"), access.View); d != access.Forbidden {
		t.Fatalf("no authorizer = %v, want Forbidden (fail closed)", d)
	}
}

func TestSuperAdminBypassesPermissionsButNotAuthentication(t *testing.T) {
	g := gate(grants{}, "root")
	g.SuperAdmin = func(_ context.Context, p access.AuthenticatedPrincipal) bool { return p.ID() == "root" }
	if d := decide(t, g, rules("invoice"), access.ForceDelete); d != access.Allowed {
		t.Fatalf("super admin = %v", d)
	}
	g2 := gate(grants{}, "")
	g2.SuperAdmin = func(context.Context, access.AuthenticatedPrincipal) bool { return true }
	if d := decide(t, g2, rules("invoice"), access.View); d != access.Unauthenticated {
		t.Fatalf("guest = %v", d)
	}
}

func TestAuthorizerErrorFailsClosedWithTheError(t *testing.T) {
	boom := errors.New("db down")
	g := gate(access.AuthorizerFunc(func(context.Context, access.AuthenticatedPrincipal, access.Check) (bool, error) { return false, boom }), "1")
	d, err := g.Decide(context.Background(), rules("invoice"), access.View)
	if !errors.Is(err, boom) || d == access.Allowed {
		t.Fatalf("got %v, %v", d, err)
	}
}

func TestOwnScopeAppliesOnlyToTheViewOwnHolder(t *testing.T) {
	g := gate(grants{"2": {"viewOwn:invoice"}, "3": {"view:invoice"}}, "2")
	ctx := context.Background()
	owner, restricted, err := g.OwnScope(ctx, rules("invoice"))
	if err != nil || !restricted || owner != "2" {
		t.Fatalf("viewOwn holder: %q %v %v", owner, restricted, err)
	}
	if _, restricted, _ = gate(grants{"3": {"view:invoice"}}, "3").OwnScope(ctx, rules("invoice")); restricted {
		t.Fatal("a user without viewOwn must be unrestricted")
	}
	if _, restricted, _ = g.OwnScope(ctx, rules()); restricted {
		t.Fatal("a table without pmsName has no own-records scope")
	}
	if _, restricted, _ = gate(grants{"2": {"viewOwn:invoice"}}, "").OwnScope(ctx, rules("invoice")); restricted {
		t.Fatal("a guest has no own-records scope (table auth decides)")
	}
	g.SuperAdmin = func(context.Context, access.AuthenticatedPrincipal) bool { return true }
	if _, restricted, _ = g.OwnScope(ctx, rules("invoice")); restricted {
		t.Fatal("a super admin is never restricted to own records")
	}
	g.SuperAdmin = nil
	g.NoOwnRecords = true
	if _, restricted, _ = g.OwnScope(ctx, rules("invoice")); restricted {
		t.Fatal("NoOwnRecords turns own-records scoping off")
	}
}

func TestViewOwnIsAskedAsItsOwnAction(t *testing.T) {
	var got access.Check
	g := gate(access.AuthorizerFunc(func(_ context.Context, _ access.AuthenticatedPrincipal, c access.Check) (bool, error) {
		got = c
		return false, nil
	}), "1")
	if _, _, err := g.OwnScope(context.Background(), rules("invoice", "bill")); err != nil {
		t.Fatal(err)
	}
	if got.Action != access.ViewOwn || join(got.Permissions) != "viewOwn:invoice,viewOwn:bill" {
		t.Fatalf("asked %+v", got)
	}
}

type editor struct {
	ID   int64
	Role string
}

func TestFromAbilityAdaptsAHostPolicy(t *testing.T) {
	load := func(_ context.Context, p access.AuthenticatedPrincipal) (*editor, error) {
		if p.ID() == "gone" {
			return nil, nil
		}
		return &editor{ID: 1, Role: map[string]string{"1": "editor", "2": "guest"}[p.ID()]}, nil
	}
	az := access.FromAbility(load, func(c access.Check) auth.Ability[editor] {
		return func(_ context.Context, u *editor) error {
			if c.Action == access.View {
				return auth.Allow(u.Role == "editor")
			}
			return auth.Deny("no")
		}
	})
	check := access.Check{Table: "posts", Action: access.View, Permissions: []string{"view:post"}}
	ctx := context.Background()
	if ok, err := az.Allows(ctx, access.NewPrincipal("1"), check); !ok || err != nil {
		t.Fatalf("editor: %v %v", ok, err)
	}
	if ok, err := az.Allows(ctx, access.NewPrincipal("2"), check); ok || err != nil {
		t.Fatalf("guest role must be a denial, not an error: %v %v", ok, err)
	}
	if ok, err := az.Allows(ctx, access.NewPrincipal("gone"), check); ok || err != nil {
		t.Fatalf("unknown user: %v %v", ok, err)
	}
	check.Action = access.Create
	if ok, _ := az.Allows(ctx, access.NewPrincipal("1"), check); ok {
		t.Fatal("deny from the ability must be false")
	}
	failing := access.FromAbility(load, func(access.Check) auth.Ability[editor] {
		return func(context.Context, *editor) error { return errors.New("db down") }
	})
	if _, err := failing.Allows(ctx, access.NewPrincipal("1"), check); err == nil {
		t.Fatal("a non-denial error must surface")
	}
}
