// Package querycache caches the list and show reads of the tables that opt in
// (PHP QueryCacheService / RecordCacheService).
//
// Every key carries a per-(tenant, table) namespace version held in the
// application's cache store: a committed write bumps the version, so the entries
// of the old version are never read again and simply expire. Authorization runs
// before any lookup (the HTTP layer asks the cache only after it), and the key
// folds in everything that changes what a caller sees: the tenant, the
// own-records owner, whether the caller is authenticated, the table, the kind of
// read, the record id and the full query.
package querycache

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"go.laravel.com/cache"

	"github.com/sopheaksem9999/sp-api-go/schema"
)

// namespaceTTL is how long a namespace counter lives: ten years (PHP
// NAMESPACE_SEED_TTL). A TTL is required so the seed goes through the store's
// atomic add.
const namespaceTTL = 10 * 365 * 24 * time.Hour

// Options are the cache settings (PHP record.cache).
type Options struct {
	Enabled bool
	TTL     time.Duration
	Prefix  string
}

// Service reads and writes cached responses under per-(tenant, table) versions.
type Service struct{ opts Options }

// New returns a service. An empty prefix is `sp_laravel_api`; a zero TTL is an hour.
func New(opts Options) *Service {
	if opts.Prefix == "" {
		opts.Prefix = "sp_laravel_api"
	}
	if opts.TTL <= 0 {
		opts.TTL = time.Hour
	}
	return &Service{opts: opts}
}

// Enabled reports whether caching is on globally.
func (s *Service) Enabled() bool { return s != nil && s.opts.Enabled }

// Request describes one read.
type Request struct {
	Kind         string // "list" or "show"
	Table        *schema.TableSchema
	TenantScoped bool   // the table is tenant scoped and tenancy is on
	TenantID     string // the request's tenant
	OwnerToken   string // own-records restriction of the caller, "" when none
	Authed       bool
	ID           string // the record, for a show
	Query        url.Values
}

// Entry is a cached response.
type Entry struct {
	Data    any
	Meta    map[string]any
	Headers map[string]string
}

// Stats counts the cache activity of one request (PHP QueryCacheService::requestStats).
type Stats struct {
	hits, misses, puts, nsReads, bumps atomic.Int64
}

type statsKey struct{}

// WithStats returns a context that collects the cache activity of a request.
func WithStats(ctx context.Context) (context.Context, *Stats) {
	st := &Stats{}
	return context.WithValue(ctx, statsKey{}, st), st
}

func statsOf(ctx context.Context) *Stats {
	st, _ := ctx.Value(statsKey{}).(*Stats)
	return st
}

// Map is the diagnostics map of X-Debug (`meta.debug.cache_stats`).
func (s *Stats) Map() map[string]any {
	if s == nil {
		return nil
	}
	return map[string]any{
		"cache_hits": s.hits.Load(), "cache_misses": s.misses.Load(), "cache_puts": s.puts.Load(),
		"namespace_reads": s.nsReads.Load(), "namespace_memo_hits": int64(0),
		"invalidation_bumps": s.bumps.Load(), "invalidation_dedupe_hits": int64(0),
	}
}

// Cacheable reports whether the read may be served from and stored in the
// cache: the cache is on, the table opted in, and the request is not a dynamic
// query (PHP skips `search`, `filter` and `where`) nor an include, whose rows
// live in tables this table's version does not cover.
func (s *Service) Cacheable(r Request) bool {
	if !s.Enabled() || r.Table == nil {
		return false
	}
	if on, _ := r.Table.IsCached(); !on {
		return false
	}
	for _, param := range []string{"search", "filter", "where", "with"} {
		if _, has := r.Query[param]; has {
			return false
		}
	}
	for key := range r.Query {
		if strings.HasPrefix(key, "filter[") {
			return false
		}
	}
	for _, sel := range r.Query["select"] {
		if strings.Contains(sel, "(") {
			return false
		}
	}
	return true
}

// TenantKey is the tenant segment of keys and namespaces: the tenant id for a
// tenant-scoped table, "global" otherwise (PHP resolveTenantCacheKey).
func TenantKey(scoped bool, tenant string) string {
	if !scoped || tenant == "" {
		return "global"
	}
	return tenant
}

func (s *Service) namespace(table, tenantKey string) string {
	return fmt.Sprintf("%sns:table:%s:tenant:%s", s.opts.Prefix+":", table, tenantKey)
}

// Namespace is the cache key that holds a table's namespace version (for the
// cache:status command; the tenant segment is TenantKey's).
func (s *Service) Namespace(table, tenantKey string) string { return s.namespace(table, tenantKey) }

// Version reads a table's namespace version (1 until the first bump).
func (s *Service) Version(ctx context.Context, table, tenantKey string) (int64, error) {
	if st := statsOf(ctx); st != nil {
		st.nsReads.Add(1)
	}
	v, ok, err := cache.Get[int64](ctx, s.namespace(table, tenantKey))
	if err != nil {
		return 0, err
	}
	if !ok || v < 1 {
		return 1, nil
	}
	return v, nil
}

// Bump moves a table's namespace to its next version. The counter is seeded at
// 1 first, so the first bump lands on 2: an unseeded namespace already reads as
// version 1, and entries cached under it must stop matching.
func (s *Service) Bump(ctx context.Context, table, tenantKey string) error {
	key := s.namespace(table, tenantKey)
	if _, err := cache.Add(ctx, key, int64(1), namespaceTTL); err != nil {
		return err
	}
	if _, err := cache.IncrementOrAdd(ctx, key, 1, namespaceTTL); err != nil {
		return err
	}
	if st := statsOf(ctx); st != nil {
		st.bumps.Add(1)
	}
	return nil
}

// Key builds the cache key of a read.
func (s *Service) Key(ctx context.Context, r Request) (string, error) {
	tenant := TenantKey(r.TenantScoped, r.TenantID)
	version, err := s.Version(ctx, r.Table.Name(), tenant)
	if err != nil {
		return "", err
	}
	h := md5.New()
	fmt.Fprintf(h, "%s|%s|auth=%t|own=%s|", r.Kind, r.ID, r.Authed, r.OwnerToken)
	keys := make([]string, 0, len(r.Query))
	for k := range r.Query {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Fprintf(h, "%q=%q&", k, r.Query[k])
	}
	return fmt.Sprintf("%srecord_%s:table:%s:tenant:%s:v%d:%s", s.opts.Prefix+":", r.Kind, r.Table.Name(), tenant, version, hex.EncodeToString(h.Sum(nil))), nil
}

type stored struct {
	Data    any               `json:"data"`
	Meta    map[string]any    `json:"meta,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
}

// Load returns a cached entry. A store that fails reads as a miss.
func (s *Service) Load(ctx context.Context, key string) (*Entry, bool) {
	raw, ok, err := cache.Get[string](ctx, key)
	st := statsOf(ctx)
	if err != nil || !ok {
		if st != nil {
			st.misses.Add(1)
		}
		return nil, false
	}
	dec := json.NewDecoder(bytes.NewReader([]byte(raw)))
	dec.UseNumber()
	var out stored
	if err := dec.Decode(&out); err != nil {
		if st != nil {
			st.misses.Add(1)
		}
		return nil, false
	}
	if st != nil {
		st.hits.Add(1)
	}
	return &Entry{Data: restoreNumbers(out.Data), Meta: asMap(restoreNumbers(out.Meta)), Headers: out.Headers}, true
}

func asMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

// restoreNumbers turns the json.Number the decoder kept into int64 when it fits
// and float64 otherwise, so an integer above 2^53 stays exact.
func restoreNumbers(v any) any {
	switch x := v.(type) {
	case json.Number:
		if n, err := strconv.ParseInt(x.String(), 10, 64); err == nil {
			return n
		}
		f, _ := x.Float64()
		return f
	case map[string]any:
		for k, item := range x {
			x[k] = restoreNumbers(item)
		}
		return x
	case []any:
		for i, item := range x {
			x[i] = restoreNumbers(item)
		}
		return x
	}
	return v
}

// Store caches an entry for ttl.
func (s *Service) Store(ctx context.Context, key string, e *Entry, ttl time.Duration) error {
	raw, err := json.Marshal(stored{Data: e.Data, Meta: e.Meta, Headers: e.Headers})
	if err != nil {
		return err
	}
	if err := cache.Put(ctx, key, string(raw), ttl); err != nil {
		return err
	}
	if st := statsOf(ctx); st != nil {
		st.puts.Add(1)
	}
	return nil
}

// TTLFor is the entry lifetime of a table: its own override, else the global TTL.
func (s *Service) TTLFor(t *schema.TableSchema) time.Duration {
	if t != nil {
		if on, secs := t.IsCached(); on && secs > 0 {
			return time.Duration(secs) * time.Second
		}
	}
	return s.opts.TTL
}
