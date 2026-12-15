package attachments

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/sopheaksem9999/sp-api-go/crud"
)

// CleanOptions are the options of CleanTemp (PHP `clean-temp-attachments`).
type CleanOptions struct {
	// Minutes is the retention for a temporary file with no `temp_timeout`; 0
	// uses the configured lifetime.
	Minutes int
	// DryRun counts and removes nothing.
	DryRun bool
}

// CleanReport says what CleanTemp found and did.
type CleanReport struct {
	Found, Deleted, Failed int
}

// CleanTemp removes the temporary attachments whose time is up, across every
// tenant: a row whose `temp_timeout` has passed, or with none and created more
// than the retention ago. Each goes through the record service (as the tenant of
// the row), so its links go with it, its file is removed after the commit and
// the delete hooks (audit, webhooks, realtime) fire. One that fails is counted
// and skipped; it does not stop the rest.
func (c *Core) CleanTemp(ctx context.Context, o CleanOptions) (CleanReport, error) {
	if o.Minutes < 0 {
		return CleanReport{}, fmt.Errorf("attachments: retention minutes must be greater than 0")
	}
	retention := c.Settings.tempLifetime()
	if o.Minutes > 0 {
		retention = time.Duration(o.Minutes) * time.Minute
	}
	now := c.now(ctx)
	cutoff := now.Add(-retention)
	due := func(row Row) bool {
		if !IsTemp(str1(row, "visibility")) {
			return false
		}
		if v := strings.TrimSpace(str1(row, "temp_timeout")); v != "" {
			at, ok := parseTime(v)
			return ok && !at.After(now)
		}
		created, ok := parseTime(str1(row, "created_at"))
		return ok && created.Before(cutoff)
	}
	var rep CleanReport
	after := ""
	for {
		page, err := c.rows(ctx, crud.Caller{}, Table, crud.RowsQuery{
			AnyTenant: true, AfterKey: after, Limit: 200,
			In:             map[string][]any{"visibility": {"temp_private", "temp_public"}},
			IncludeTrashed: true, // a trashed temporary file still expires
		})
		if err != nil {
			return rep, err
		}
		for _, row := range page {
			after = str1(row, "id")
			if !due(row) {
				continue
			}
			rep.Found++
			if o.DryRun {
				continue
			}
			if err := c.removeExpired(ctx, row); err != nil {
				warn(ctx, "cleaning a temporary attachment failed", err)
				rep.Failed++
				continue
			}
			rep.Deleted++
		}
		if len(page) < 200 {
			return rep, nil
		}
	}
}

func (c *Core) removeExpired(ctx context.Context, row Row) error {
	caller := crud.Caller{}
	if col := c.Settings.TenantColumn; col != "" {
		caller.TenantID = str1(row, col)
	}
	id := str1(row, "id")
	return c.Records.Transaction(ctx, caller, func(ctx context.Context) error {
		links, err := c.rows(ctx, caller, LinksTable, crud.RowsQuery{Equal: map[string]any{"attachment_id": id}})
		if err != nil {
			return err
		}
		for _, l := range links {
			if _, err := c.Records.Delete(ctx, c.table(LinksTable), caller, str1(l, "id")); err != nil {
				return err
			}
		}
		return c.purge(ctx, caller, Table, id)
	})
}
