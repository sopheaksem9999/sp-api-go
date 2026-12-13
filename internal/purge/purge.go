// Package purge deletes the rows of a log-like table that are older than a
// cutoff, in batches (PHP `clean-audit-logs`: DB::table()->where('created_at',
// '<', cutoff)->limit(n)->delete()). The sweep covers every tenant and raises
// no record events: the rows are the package's own logs.
package purge

import (
	"context"
	"errors"
	"regexp"
	"time"

	"go.laravel.com/db"
)

// Options select what Run removes.
type Options struct {
	Table, Key, Column string
	Before             time.Time
	// Batch is how many rows one DELETE removes.
	Batch  int
	DryRun bool
	// Each is called with the number of rows a batch removed (a progress hook).
	Each func(n int)
}

// Report says how many rows were older than the cutoff and how many went.
type Report struct{ Found, Deleted int }

var identifier = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// Format is how a cutoff is bound: `Y-m-d H:i:s`, UTC.
const Format = "2006-01-02 15:04:05"

// Run counts the rows with Column before the cutoff and, unless DryRun, deletes
// them Batch at a time.
func Run(ctx context.Context, o Options) (Report, error) {
	if !identifier.MatchString(o.Table) || !identifier.MatchString(o.Key) || !identifier.MatchString(o.Column) {
		return Report{}, errors.New("purge: table, key and column must be plain identifiers")
	}
	if o.Batch < 1 {
		return Report{}, errors.New("purge: the batch size must be at least 1")
	}
	cutoff := o.Before.UTC().Format(Format)
	old := func() *db.Query { return db.Table(o.Table).Where(o.Column, "<", cutoff) }

	found, err := old().Count(ctx)
	if err != nil {
		return Report{}, err
	}
	rep := Report{Found: int(found)}
	if o.DryRun || found == 0 {
		return rep, nil
	}
	for {
		ids, err := old().OrderBy(o.Key).Limit(o.Batch).Pluck[any](ctx, o.Key)
		if err != nil {
			return rep, err
		}
		if len(ids) == 0 {
			return rep, nil
		}
		n, err := db.Table(o.Table).WhereIn(o.Key, ids).Delete(ctx)
		if err != nil {
			return rep, err
		}
		rep.Deleted += int(n)
		if o.Each != nil {
			o.Each(int(n))
		}
		if n == 0 {
			return rep, nil
		}
	}
}
