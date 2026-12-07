// Package pagecache is a full-page cache for guest GET requests in Laravel for Go, with
// runtime controls: pause/resume, flush, forget one path, and hit/miss stats.
//
// Requests carrying visitor state (an Authorization header, a remember_* cookie or a
// logged-in user) always bypass the cache. Only 200 responses with a buffered body, without
// no-store and without non-routine cookies are stored.
package pagecache

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/auth"
	"go.laravel.com/web"
)

// Config holds the package settings.
type Config struct {
	Enabled bool          // PAGE_CACHE_ENABLED, default true
	TTL     time.Duration // PAGE_CACHE_TTL (seconds), default 3600, 0 = until flushed
	// IncludeQueryString keys pages by their sorted query (?a&b = ?b&a);
	// PAGE_CACHE_INCLUDE_QUERY_STRING, default true.
	IncludeQueryString bool
	// ThemeCookie varies the key by this cookie (light vs anything else); default "theme",
	// "" = off.
	ThemeCookie string
	// VaryAcceptEncoding varies the key by the normalized Accept-Encoding. Default true.
	VaryAcceptEncoding bool
	// SMaxAge, when > 0, gives hits Cache-Control: public, s-maxage=N;
	// PAGE_CACHE_EARLY_S_MAXAGE.
	SMaxAge int
}

// DefaultConfig is the config without env vars.
func DefaultConfig() Config {
	return Config{Enabled: true, TTL: time.Hour, IncludeQueryString: true, ThemeCookie: "theme", VaryAcceptEncoding: true}
}

// Stats are the hit/miss counters and state.
type Stats struct {
	Enabled, Paused bool
	Version         uint64
	Hits, Misses    uint64
	HitRatio        float64 // 0 before the first lookup
}

type page struct {
	body   []byte
	header http.Header
	stored time.Time
}

// Cache is the page cache, kept per process. It is also the middleware.
type Cache struct {
	configure []func(cfg *Config)
	config    Config

	paused, version, hits, misses atomic.Uint64
	mu                            sync.Mutex
	// ponytail: per-process memory; move to the app cache to share pages across instances.
	pages        map[string]page
	pathVersions map[string]uint64
}

// New returns the package. configure runs after the env vars.
func New(configure ...func(cfg *Config)) *Cache {
	cfg := DefaultConfig()
	for _, c := range configure {
		c(&cfg)
	}
	return &Cache{configure: configure, config: cfg}
}

// Register reads PAGE_CACHE_*. Add the cache to the routes it should serve:
// route.Middleware(cache), or m.Web.Append(cache) for every web route.
func (c *Cache) Register(app *laravel.Registrar) error {
	env := app.Env()
	cfg := DefaultConfig()
	cfg.Enabled = env.Bool("PAGE_CACHE_ENABLED", cfg.Enabled)
	cfg.TTL = time.Duration(env.Int("PAGE_CACHE_TTL", 3600)) * time.Second
	cfg.IncludeQueryString = env.Bool("PAGE_CACHE_INCLUDE_QUERY_STRING", cfg.IncludeQueryString)
	cfg.SMaxAge = env.Int("PAGE_CACHE_EARLY_S_MAXAGE", 0)
	for _, f := range c.configure {
		f(&cfg)
	}
	c.config = cfg
	app.Services(c)
	return nil
}

// From resolves the registered cache.
func From(ctx context.Context) *Cache { return laravel.ServicesOf[*Cache](ctx) }

// IsActive reports whether the cache is enabled and not paused.
func (c *Cache) IsActive() bool { return c.config.Enabled && c.paused.Load() == 0 }

// Pause stops serving and storing pages until Resume.
func (c *Cache) Pause() { c.paused.Store(1) }

// Resume undoes Pause.
func (c *Cache) Resume() { c.paused.Store(0) }

// Flush drops every page and resets the counters.
func (c *Cache) Flush() {
	c.version.Add(1)
	c.mu.Lock()
	c.pages = nil
	c.mu.Unlock()
	c.hits.Store(0)
	c.misses.Store(0)
}

// Forget invalidates one path (all its query, theme and encoding variants).
func (c *Cache) Forget(path string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pathVersions == nil {
		c.pathVersions = map[string]uint64{}
	}
	c.pathVersions[NormalizePath(path)]++
}

// Stats returns the counters.
func (c *Cache) Stats() Stats {
	s := Stats{Enabled: c.config.Enabled, Paused: c.paused.Load() == 1, Version: c.version.Load(), Hits: c.hits.Load(), Misses: c.misses.Load()}
	if total := s.Hits + s.Misses; total > 0 {
		s.HitRatio = float64(s.Hits) / float64(total)
	}
	return s
}

func (c *Cache) key(r *web.Request) string {
	path := NormalizePath(r.URL.Path)
	c.mu.Lock()
	pathVersion := c.pathVersions[path]
	c.mu.Unlock()
	key := fmt.Sprintf("page:%d", c.version.Load())
	if c.config.ThemeCookie != "" {
		theme := "dark"
		if r.CookieValue(c.config.ThemeCookie) == "light" {
			theme = "light"
		}
		key += ":" + theme
	}
	if c.config.VaryAcceptEncoding {
		key += ":" + NormalizeAcceptEncoding(r.Header.Get("Accept-Encoding"))
	}
	key += fmt.Sprintf(":%s.%d", path, pathVersion)
	if query := r.URL.RawQuery; c.config.IncludeQueryString && query != "" {
		pairs := strings.Split(query, "&")
		slices.Sort(pairs)
		key += "?" + strings.Join(pairs, "&")
	}
	return key
}

// Handle implements web.Middleware: serve guest GET pages from the cache, storing cacheable
// misses.
func (c *Cache) Handle(r *web.Request, next web.Next) *web.Response {
	if !c.IsActive() || r.Method != http.MethodGet || carriesVisitorState(r) {
		return next(r)
	}
	key := c.key(r)
	c.mu.Lock()
	p, ok := c.pages[key]
	c.mu.Unlock()
	if ok && (c.config.TTL <= 0 || time.Since(p.stored) < c.config.TTL) {
		c.hits.Add(1)
		res := &web.Response{Status: http.StatusOK, Header: p.header.Clone(), Body: p.body}
		res.Header.Set("X-Page-Cache", "HIT")
		if c.config.SMaxAge > 0 {
			res.Header.Set("Cache-Control", fmt.Sprintf("public, s-maxage=%d", c.config.SMaxAge))
		}
		return res
	}
	c.misses.Add(1)

	res := next(r)
	if (res.Status != 0 && res.Status != http.StatusOK) || res.Body == nil ||
		strings.Contains(strings.Join(res.Header.Values("Cache-Control"), ","), "no-store") ||
		!onlyRoutineCookies(res) {
		return res
	}
	header := res.Header.Clone()
	header.Del("Set-Cookie")
	header.Del("Date")
	c.mu.Lock()
	if c.pages == nil {
		c.pages = map[string]page{}
	}
	c.pages[key] = page{body: slices.Clone(res.Body), header: header, stored: time.Now()}
	c.mu.Unlock()
	return res
}

// carriesVisitorState: an Authorization header, a remember_* cookie or a logged-in user means
// a personal page. Guests with a plain session stay cacheable.
func carriesVisitorState(r *web.Request) bool {
	if r.Header.Get("Authorization") != "" || auth.ID(r) != "" {
		return true
	}
	return slices.ContainsFunc(r.Cookies(), func(c *http.Cookie) bool { return strings.HasPrefix(c.Name, "remember_") })
}

// onlyRoutineCookies: cookies other than the session and XSRF-TOKEN mean a personal response.
func onlyRoutineCookies(res *web.Response) bool {
	routine := func(name string) bool { return strings.HasSuffix(name, "_session") || name == "XSRF-TOKEN" }
	for _, cookie := range res.Cookies() {
		if !routine(cookie.Name) {
			return false
		}
	}
	for _, line := range res.Header.Values("Set-Cookie") {
		name, _, _ := strings.Cut(line, "=")
		if !routine(strings.TrimSpace(name)) {
			return false
		}
	}
	return true
}

// NormalizePath is / for the root, else the path without slashes at the ends.
func NormalizePath(path string) string {
	path, _, _ = strings.Cut(path, "?")
	path, _, _ = strings.Cut(path, "#")
	if path = strings.Trim(path, "/"); path == "" {
		return "/"
	}
	return path
}

// NormalizeAcceptEncoding returns sorted, de-duplicated encodings without q-values (br+gzip),
// identity when empty.
func NormalizeAcceptEncoding(value string) string {
	var tokens []string
	for part := range strings.SplitSeq(value, ",") {
		token, _, _ := strings.Cut(part, ";")
		if token = strings.ToLower(strings.TrimSpace(token)); token != "" {
			tokens = append(tokens, token)
		}
	}
	slices.Sort(tokens)
	if tokens = slices.Compact(tokens); len(tokens) == 0 {
		return "identity"
	}
	return strings.Join(tokens, "+")
}
