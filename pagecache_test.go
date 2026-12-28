package pagecache_test

import (
	"fmt"
	"strconv"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/laraveltest"
	"go.laravel.com/routing"
	"go.laravel.com/web"

	pc "github.com/jeffersongoncalves/laravel-go-page-cache"
)

func TestNormalizers(t *testing.T) {
	for in, want := range map[string]string{"/": "/", "/blog/post/?x=1": "blog/post"} {
		if got := pc.NormalizePath(in); got != want {
			t.Errorf("NormalizePath(%q) = %q", in, got)
		}
	}
	for in, want := range map[string]string{"gzip, br;q=0.9, GZIP": "br+gzip", "": "identity"} {
		if got := pc.NormalizeAcceptEncoding(in); got != want {
			t.Errorf("NormalizeAcceptEncoding(%q) = %q", in, got)
		}
	}
}

type User struct {
	ID       int64
	Password string
}

func (u User) AuthIdentifier() string    { return strconv.FormatInt(u.ID, 10) }
func (u User) AuthPassword() string      { return u.Password }
func (u User) AuthRememberToken() string { return "" }

func TestCachesGuestPagesAndBypassesVisitors(t *testing.T) {
	renders := 0
	cache := pc.New()
	client := laraveltest.New(t, laravel.Options{
		Packages: []laravel.Package{cache},
		Routes: laravel.Routes{Web: func(route *routing.Router, _ *config.Config) {
			route.Middleware(cache).Get("/page", func(*web.Request) *web.Response {
				renders++
				return web.Text(fmt.Sprintf("render %d", renders))
			})
		}},
	})

	client.Get("/page").AssertSee("render 1")
	client.Get("/page").AssertSee("render 1").AssertHeader("X-Page-Cache", "HIT")

	// Query order doesn't matter, but a different query is a different page.
	client.Get("/page?b=2&a=1")
	client.Get("/page?a=1&b=2").AssertSee("render 2")

	client.WithHeader("Authorization", "Bearer token").Get("/page").AssertSee("render 3")

	cache.Forget("/page")
	client.Get("/page").AssertSee("render 4")

	cache.Pause()
	client.Get("/page").AssertSee("render 5")
	cache.Resume()

	if s := cache.Stats(); s.Hits < 2 || s.Misses < 3 {
		t.Errorf("stats = %+v", s)
	}
	cache.Flush()
	if s := cache.Stats(); s.Hits != 0 || s.Version != 1 {
		t.Errorf("after flush = %+v", s)
	}
	client.Get("/page").AssertSee("render 6")

	client.ActingAs(&User{ID: 1}).Get("/page").AssertSee("render 7")
}
