package commands

import (
	"context"
	"flag"
	"fmt"
	"strconv"
	"strings"
	"time"

	"go.laravel.com/console"
	"go.laravel.com/date"
	"go.laravel.com/db"

	"github.com/sopheaksem9999/sp-api-go/internal/purge"
	"github.com/sopheaksem9999/sp-api-go/modules/attachments"
	"github.com/sopheaksem9999/sp-api-go/modules/audit"
	"github.com/sopheaksem9999/sp-api-go/modules/webhooks"
)

// maxBatch bounds --batch-size: one DELETE removes at most this many rows.
const maxBatch = 100000

// intOption reads an optional integer option; set is false when it was not given.
func intOption(raw string) (n int, set bool, err error) {
	if strings.TrimSpace(raw) == "" {
		return 0, false, nil
	}
	n, err = strconv.Atoi(strings.TrimSpace(raw))
	return n, true, err
}

// confirm asks unless the run is forced or a dry run. It reports whether to go on.
func confirm(ctx context.Context, c *console.Console, force, dry bool, question string) (bool, error) {
	if force || dry {
		return true, nil
	}
	yes, err := c.Confirm(ctx, question, false)
	if err != nil {
		return false, fail(c, 1, "Pass --force to run without a prompt.")
	}
	if !yes {
		c.Info("Operation cancelled.")
	}
	return yes, nil
}

// logCleanup is what clean-audit-logs and clean-webhook-deliveries share: a
// table of log rows older than a retention, removed in batches.
type logCleanup struct {
	env                      *Env
	dryRun, force            bool
	days, batch              string
	table, noun, none, title string
	retention                func(Settings) int
	retentionEnv             string
	refuse                   func(Settings) string
}

func (l *logCleanup) flags(f *flag.FlagSet) {
	f.BoolVar(&l.dryRun, "dry-run", false, "Show what would be deleted without actually deleting")
	f.BoolVar(&l.force, "force", false, "Force deletion without confirmation")
	f.StringVar(&l.days, "days", "", "Override the retention days from the settings")
	f.StringVar(&l.batch, "batch-size", "1000", "Number of records to delete per batch")
}

func (l *logCleanup) run(ctx context.Context, c *console.Console) error {
	s := l.env.Settings
	if msg := l.refuse(s); msg != "" {
		return fail(c, 1, "%s", msg)
	}
	days, given, err := intOption(l.days)
	if err != nil {
		return fail(c, 1, "--days must be a whole number.")
	}
	if !given {
		days = l.retention(s)
		if days == 0 {
			return fail(c, 1, "No retention period configured. Set %s or use --days.", l.retentionEnv)
		}
	}
	if days <= 0 {
		return fail(c, 1, "Retention days must be greater than 0.")
	}
	batch, _, err := intOption(l.batch)
	if err != nil || batch < 1 || batch > maxBatch {
		return fail(c, 1, "--batch-size must be between 1 and %d.", maxBatch)
	}
	cutoff := date.Now(ctx).UTC().AddDate(0, 0, -days)
	c.Info(l.title)
	c.Linef("Retention period: %d days", days)
	c.Line("Cutoff date: " + cutoff.Format(purge.Format))
	c.Linef("Batch size: %d", batch)
	if l.dryRun {
		c.Warn("DRY RUN MODE - No data will be deleted")
	}

	opts := purge.Options{Table: l.table, Key: "id", Column: "created_at", Before: cutoff, Batch: batch, DryRun: true}
	found, err := purge.Run(ctx, opts)
	if err != nil {
		return fail(c, 1, "The cleanup failed: the %s table could not be read.", l.table)
	}
	if found.Found == 0 {
		c.Infof("No %s found older than %d days.", l.none, days)
		return nil
	}
	c.Linef("Records to be deleted: %d", found.Found)
	if l.dryRun {
		c.Infof("DRY RUN: Would delete %d %s.", found.Found, l.noun)
		return nil
	}
	if proceed, err := confirm(ctx, c, l.force, l.dryRun, fmt.Sprintf("Are you sure you want to delete %d %s?", found.Found, l.noun)); err != nil || !proceed {
		return err
	}
	opts.DryRun = false
	done, err := purge.Run(ctx, opts)
	if err != nil {
		return fail(c, 1, "The cleanup failed after deleting %d %s.", done.Deleted, l.noun)
	}
	c.Infof("Successfully deleted %d %s.", done.Deleted, l.noun)
	if left, err := db.Table(l.table).Count(ctx); err == nil {
		c.Linef("Remaining %s: %d", l.noun, left)
	}
	return nil
}

type cleanAuditLogs struct{ logCleanup }

func (*cleanAuditLogs) Name() string      { return "sp-api:clean-audit-logs" }
func (*cleanAuditLogs) Aliases() []string { return []string{"sp-laravel-api:clean-audit-logs"} }
func (*cleanAuditLogs) Description() string {
	return "Clean old audit logs based on the retention setting"
}
func (a *cleanAuditLogs) Flags(f *flag.FlagSet) { a.flags(f) }

func (a *cleanAuditLogs) Run(ctx context.Context, c *console.Console) error {
	return a.run(ctx, c)
}

func newCleanAuditLogs(e *Env) *cleanAuditLogs {
	return &cleanAuditLogs{logCleanup{
		env: e, table: audit.Table, noun: "audit log records", none: "audit logs", title: "Audit Log Cleanup",
		retention: func(s Settings) int { return s.AuditRetentionDays }, retentionEnv: "SP_LARAVEL_API_AUDIT_LOG_RETENTION_DAYS",
		refuse: func(s Settings) string {
			switch {
			case !s.Audit:
				return "The audit module is disabled (SP_LARAVEL_API_AUDIT_LOG_ENABLED): there is nothing to clean."
			case s.AuditArchive:
				return "SP_LARAVEL_API_AUDIT_LOG_ARCHIVE_ENABLED is on, but archiving is not supported by sp-api-go: refusing to delete logs that should be archived. Archive them yourself, then turn the setting off."
			}
			return ""
		},
	}}
}

type cleanWebhookDeliveries struct{ logCleanup }

func (*cleanWebhookDeliveries) Name() string { return "sp-api:clean-webhook-deliveries" }
func (*cleanWebhookDeliveries) Description() string {
	return "Clean old webhook deliveries based on the retention setting"
}
func (w *cleanWebhookDeliveries) Flags(f *flag.FlagSet) { w.flags(f) }
func (w *cleanWebhookDeliveries) Run(ctx context.Context, c *console.Console) error {
	return w.run(ctx, c)
}

func newCleanWebhookDeliveries(e *Env) *cleanWebhookDeliveries {
	return &cleanWebhookDeliveries{logCleanup{
		env: e, table: webhooks.DeliveriesTable, noun: "webhook deliveries", none: "webhook deliveries", title: "Webhook Delivery Cleanup",
		retention: func(s Settings) int { return s.WebhooksRetentionDays }, retentionEnv: "SP_LARAVEL_API_WEBHOOKS_RETENTION_DAYS",
		refuse: func(s Settings) string {
			if !s.Webhooks {
				return "The webhooks module is disabled (SP_LARAVEL_API_WEBHOOKS_ENABLED): there is nothing to clean."
			}
			return ""
		},
	}}
}

// cleanTempAttachments (PHP `clean-temp-attachments`).
type cleanTempAttachments struct {
	env           *Env
	dryRun, force bool
	minutes       string
}

func (*cleanTempAttachments) Name() string { return "sp-api:clean-temp-attachments" }
func (*cleanTempAttachments) Aliases() []string {
	return []string{"sp-laravel-api:clean-temp-attachments"}
}
func (*cleanTempAttachments) Description() string {
	return "Clean old temporary attachments based on the retention setting"
}
func (t *cleanTempAttachments) Flags(f *flag.FlagSet) {
	f.BoolVar(&t.dryRun, "dry-run", false, "Show what would be deleted without actually deleting")
	f.BoolVar(&t.force, "force", false, "Force deletion without confirmation")
	f.StringVar(&t.minutes, "minutes", "", "Override the retention minutes from the settings")
}

func (t *cleanTempAttachments) Run(ctx context.Context, c *console.Console) error {
	if t.env.CleanTemp == nil {
		return fail(c, 1, "The attachments module is disabled (SP_ATTACHMENTS_ENABLED): there is nothing to clean.")
	}
	minutes, given, err := intOption(t.minutes)
	if err != nil || (given && minutes <= 0) {
		return fail(c, 1, "Retention minutes must be greater than 0.")
	}
	c.Info("Temporary Attachments Cleanup")
	if given {
		c.Linef("Fallback retention period: %d minutes", minutes)
		c.Line("Cutoff date: " + date.Now(ctx).UTC().Add(-time.Duration(minutes)*time.Minute).Format(time.DateTime))
	}
	if t.dryRun {
		c.Info("MODE: Dry Run (No records will be deleted)")
	}
	if proceed, err := confirm(ctx, c, t.force, t.dryRun, "Are you sure you want to delete old temporary attachments?"); err != nil || !proceed {
		return err
	}
	rep, err := t.env.CleanTemp(ctx, attachments.CleanOptions{Minutes: minutes, DryRun: t.dryRun})
	if err != nil {
		return fail(c, 1, "The cleanup failed.")
	}
	if rep.Found == 0 {
		c.Info("No temporary attachments found to clean up.")
		return nil
	}
	c.Infof("Found %d temporary attachments to delete.", rep.Found)
	if t.dryRun {
		return nil
	}
	if rep.Failed > 0 {
		c.Error(fmt.Sprintf("Failed to delete %d temporary attachments (see the log).", rep.Failed))
	}
	c.Infof("Successfully deleted %d temporary attachments.", rep.Deleted)
	return nil
}
