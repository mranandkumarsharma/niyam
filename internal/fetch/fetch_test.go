package fetch

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

type memCache struct {
	mu sync.Mutex
	m  map[string][2]string
}

func (c *memCache) Validators(u string) (string, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v := c.m[u]
	return v[0], v[1]
}
func (c *memCache) Store(u, e, l string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.m[u] = [2]string{e, l}
}

func newTestClient(cache Cache, slept *[]time.Duration) *Client {
	now := time.Unix(1_700_000_000, 0)
	return New(Options{
		Cache: cache,
		Now:   func() time.Time { return now },
		Sleep: func(_ context.Context, d time.Duration) error {
			*slept = append(*slept, d)
			now = now.Add(d)
			return nil
		},
	})
}

func TestRobotsAndConditionalGet(t *testing.T) {
	hits := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits[r.URL.Path]++
		switch r.URL.Path {
		case "/robots.txt":
			w.Write([]byte("User-agent: *\nDisallow: /private\nAllow: /private/ok\n"))
		case "/page":
			if r.Header.Get("If-None-Match") == `"v1"` {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("ETag", `"v1"`)
			w.Write([]byte("hello"))
		case "/private/ok":
			w.Write([]byte("ok"))
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()

	var slept []time.Duration
	c := newTestClient(&memCache{m: map[string][2]string{}}, &slept)
	ctx := context.Background()

	r, err := c.Get(ctx, srv.URL+"/page")
	if err != nil || string(r.Body) != "hello" {
		t.Fatalf("first get: %v %v", r, err)
	}
	r, err = c.Get(ctx, srv.URL+"/page")
	if err != nil || !r.NotModified {
		t.Fatalf("second get should be 304: %+v %v", r, err)
	}
	if _, err := c.Get(ctx, srv.URL+"/private/x"); !errors.Is(err, ErrDisallowed) {
		t.Fatalf("want disallowed, got %v", err)
	}
	if r, err := c.Get(ctx, srv.URL+"/private/ok"); err != nil || string(r.Body) != "ok" {
		t.Fatalf("allow rule should win: %v %v", r, err)
	}
	if hits["/robots.txt"] != 1 {
		t.Fatalf("robots fetched %d times", hits["/robots.txt"])
	}
	// Every request after the first waits for the per-host gap.
	if len(slept) < 3 {
		t.Fatalf("expected rate-limit waits, got %v", slept)
	}
}

func TestRetriesOn503(t *testing.T) {
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			w.WriteHeader(404) // 4xx: no restrictions
			return
		}
		n++
		if n < 3 {
			w.WriteHeader(503)
			return
		}
		w.Write([]byte("finally"))
	}))
	defer srv.Close()
	var slept []time.Duration
	c := newTestClient(nil, &slept)
	r, err := c.Get(context.Background(), srv.URL+"/x")
	if err != nil || string(r.Body) != "finally" {
		t.Fatalf("got %v %v", r, err)
	}
	if n != 3 {
		t.Fatalf("attempts = %d", n)
	}
}

func TestRobotsServerErrorDisallows(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(500)
	}))
	defer srv.Close()
	var slept []time.Duration
	c := newTestClient(nil, &slept)
	if _, err := c.Get(context.Background(), srv.URL+"/x"); !errors.Is(err, ErrDisallowed) {
		t.Fatalf("want disallowed when robots.txt errors, got %v", err)
	}
}

func TestParseRobots(t *testing.T) {
	txt := "User-agent: *\nDisallow: \nDisallow: /js\nDisallow: /css\n\nUser-agent: NiyamBot\nDisallow: /search?*q=\n"
	r := ParseRobots(txt, "NiyamBot")
	cases := map[string]bool{"/js/app.js": true, "/search?x=1&q=2": false, "/": true}
	for p, want := range cases {
		if got := r.Allowed(p); got != want {
			t.Errorf("Allowed(%q) = %v, want %v", p, got, want)
		}
	}
	star := ParseRobots(txt, "OtherBot")
	if star.Allowed("/js/x") {
		t.Error("star group should disallow /js")
	}
	if !matchRobots("/a/*.pdf$", "/a/b/c.pdf") || matchRobots("/a/*.pdf$", "/a/b/c.pdfx") {
		t.Error("wildcard/anchor matching broken")
	}
}
