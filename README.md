![Laravel Go Page Cache](banners/laravel-go-page-cache.png)

# Laravel Go Page Cache

[![Release](https://img.shields.io/github/v/release/jeffersongoncalves/laravel-go-page-cache?style=flat-square)](https://github.com/jeffersongoncalves/laravel-go-page-cache/releases)
[![Tests](https://img.shields.io/github/actions/workflow/status/jeffersongoncalves/laravel-go-page-cache/tests.yml?branch=main&label=tests&style=flat-square)](https://github.com/jeffersongoncalves/laravel-go-page-cache/actions/workflows/tests.yml)
[![License](https://img.shields.io/github/license/jeffersongoncalves/laravel-go-page-cache?style=flat-square)](LICENSE.md)

Full-page cache for guest `GET` requests in [Laravel for Go](https://go.laravel.com), with runtime controls:

- pause / resume;
- flush, or forget one path (all its query, theme and encoding variants);
- hit/miss stats;
- keys vary by sorted query string, a theme cookie and the normalized `Accept-Encoding`.

Requests carrying visitor state (an `Authorization` header, a `remember_*` cookie or a logged-in user) always bypass the cache. Only `200` responses with a buffered body, without `no-store` and without cookies other than the session and `XSRF-TOKEN` are stored.

Go port of [jeffersongoncalves/laravel-page-cache](https://github.com/jeffersongoncalves/laravel-page-cache). Pages live in process memory; the PHP package's Artisan commands are methods here.

> Laravel for Go is in beta (0.x). This module follows it and may break with it until 1.0.

## Installation

```bash
go get github.com/jeffersongoncalves/laravel-go-page-cache
```

The cache is also the middleware: register it, then put it on the routes it should serve.

```go
import pagecache "github.com/jeffersongoncalves/laravel-go-page-cache"

cache := pagecache.New()

laravel.Options{
	Packages: []laravel.Package{cache},
	Routes: laravel.Routes{Web: func(route *routing.Router, _ *config.Config) {
		route.Middleware(cache).Get("/", home)
	}},
	// or every web route:
	// Middleware: func(m *laravel.Middleware, _ *config.Config) { m.Web.Append(cache) },
}
```

Hits carry `X-Page-Cache: HIT`.

## Configuration

| Setting | Env | Default |
|---|---|---|
| `Enabled` | `PAGE_CACHE_ENABLED` | `true` |
| `TTL` | `PAGE_CACHE_TTL` | `3600` seconds; `0` = until flushed |
| `IncludeQueryString` | `PAGE_CACHE_INCLUDE_QUERY_STRING` | `true` (`?a&b` = `?b&a`) |
| `SMaxAge` | `PAGE_CACHE_EARLY_S_MAXAGE` | `0`; when > 0, hits get `Cache-Control: public, s-maxage=N` |
| `ThemeCookie` | — | `theme` (`light` vs anything else); `""` = off |
| `VaryAcceptEncoding` | — | `true` |

## Runtime controls

```go
cache := pagecache.From(r)

cache.Pause()
cache.Resume()
cache.Forget("/blog/my-post")
cache.Flush()
stats := cache.Stats() // Enabled, Paused, Version, Hits, Misses, HitRatio
```

## Testing

```bash
go test ./...
```

## License

The MIT License (MIT). See [LICENSE](LICENSE.md).
