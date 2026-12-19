// Package fetch is a polite HTTP client for crawling government websites:
// one request at a time per host with a minimum gap, robots.txt honoured,
// conditional requests so unchanged pages cost nothing, and bounded retries
// with backoff on transient errors.
package fetch

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// DefaultUserAgent identifies the crawler without personal details. Operators
// can add a contact URL with NIYAM_CONTACT_URL (see cmd/niyam).
const DefaultUserAgent = "Mozilla/5.0 (compatible; NiyamBot/0.1; open-source regulation search)"

// ErrDisallowed is returned when robots.txt forbids the URL.
var ErrDisallowed = errors.New("fetch: disallowed by robots.txt")

// ErrTooLarge is returned when a body exceeds the size limit.
var ErrTooLarge = errors.New("fetch: response too large")

// Cache stores validators for conditional requests.
type Cache interface {
	Validators(url string) (etag, lastModified string)
	Store(url, etag, lastModified string)
}

// Response is a fetched page.
type Response struct {
	URL         string
	Status      int
	Body        []byte
	ContentType string
	NotModified bool
}

// Options configures a Client.
type Options struct {
	UserAgent   string
	MinInterval time.Duration // gap between requests to one host (default 1s)
	MaxBytes    int64         // default 64 MiB
	Retries     int           // default 3
	Timeout     time.Duration // per attempt, default 60s
	Cache       Cache
	Transport   http.RoundTripper
	// Sleep is replaceable in tests.
	Sleep func(context.Context, time.Duration) error
	// Now is replaceable in tests.
	Now func() time.Time
}

// Client is safe for concurrent use; requests to one host are serialised.
type Client struct {
	opt  Options
	http *http.Client

	mu     sync.Mutex
	hosts  map[string]*hostState
	robots map[string]*Robots
}

type hostState struct {
	mu   sync.Mutex // held for the whole request, so one request per host at a time
	last time.Time
}

// New returns a Client.
func New(opt Options) *Client {
	if opt.UserAgent == "" {
		opt.UserAgent = DefaultUserAgent
	}
	if opt.MinInterval == 0 {
		opt.MinInterval = time.Second
	}
	if opt.MaxBytes == 0 {
		opt.MaxBytes = 64 << 20
	}
	if opt.Retries == 0 {
		opt.Retries = 3
	}
	if opt.Timeout == 0 {
		opt.Timeout = 60 * time.Second
	}
	if opt.Sleep == nil {
		opt.Sleep = sleepCtx
	}
	if opt.Now == nil {
		opt.Now = time.Now
	}
	return &Client{
		opt:    opt,
		http:   &http.Client{Transport: opt.Transport, Timeout: opt.Timeout},
		hosts:  map[string]*hostState{},
		robots: map[string]*Robots{},
	}
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// Get fetches a URL, honouring robots.txt and the per-host rate limit. A 304
// answer returns NotModified with no body. Non-2xx answers other than 304 are
// returned as a Response with Status set and no error, except after retries
// on 429/5xx are exhausted.
func (c *Client) Get(ctx context.Context, rawURL string) (*Response, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}
	ok, err := c.allowed(ctx, u)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrDisallowed, rawURL)
	}
	return c.do(ctx, u.String(), true)
}

func (c *Client) host(h string) *hostState {
	c.mu.Lock()
	defer c.mu.Unlock()
	hs := c.hosts[h]
	if hs == nil {
		hs = &hostState{}
		c.hosts[h] = hs
	}
	return hs
}

func (c *Client) do(ctx context.Context, rawURL string, conditional bool) (*Response, error) {
	u, _ := url.Parse(rawURL)
	hs := c.host(strings.ToLower(u.Host))
	hs.mu.Lock()
	defer hs.mu.Unlock()

	var lastErr error
	for attempt := 0; attempt <= c.opt.Retries; attempt++ {
		if wait := hs.last.Add(c.opt.MinInterval).Sub(c.opt.Now()); wait > 0 {
			if err := c.opt.Sleep(ctx, wait); err != nil {
				return nil, err
			}
		}
		resp, retryAfter, err := c.once(ctx, rawURL, conditional)
		hs.last = c.opt.Now()
		if err == nil && !retryable(resp.Status) {
			return resp, nil
		}
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, ErrTooLarge) {
				return nil, err
			}
			lastErr = err
		} else {
			lastErr = fmt.Errorf("fetch %s: status %d", rawURL, resp.Status)
		}
		if attempt == c.opt.Retries {
			break
		}
		backoff := time.Duration(2<<attempt) * time.Second // 2s, 4s, 8s
		if retryAfter > backoff && retryAfter <= 2*time.Minute {
			backoff = retryAfter
		}
		if err := c.opt.Sleep(ctx, backoff); err != nil {
			return nil, err
		}
	}
	return nil, lastErr
}

func retryable(status int) bool {
	return status == http.StatusTooManyRequests || status >= 500
}

func (c *Client) once(ctx context.Context, rawURL string, conditional bool) (*Response, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("User-Agent", c.opt.UserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,application/pdf;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "en-IN,en;q=0.9")
	if conditional && c.opt.Cache != nil {
		etag, lm := c.opt.Cache.Validators(rawURL)
		if etag != "" {
			req.Header.Set("If-None-Match", etag)
		}
		if lm != "" {
			req.Header.Set("If-Modified-Since", lm)
		}
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer res.Body.Close()

	out := &Response{URL: res.Request.URL.String(), Status: res.StatusCode, ContentType: res.Header.Get("Content-Type")}
	retryAfter := parseRetryAfter(res.Header.Get("Retry-After"), c.opt.Now())
	if res.StatusCode == http.StatusNotModified {
		out.NotModified = true
		return out, 0, nil
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, c.opt.MaxBytes+1))
	if err != nil {
		return nil, 0, err
	}
	if int64(len(body)) > c.opt.MaxBytes {
		return nil, 0, fmt.Errorf("%w: %s", ErrTooLarge, rawURL)
	}
	out.Body = body
	if res.StatusCode >= 200 && res.StatusCode < 300 && c.opt.Cache != nil {
		etag, lm := res.Header.Get("ETag"), res.Header.Get("Last-Modified")
		if etag != "" || lm != "" {
			c.opt.Cache.Store(rawURL, etag, lm)
		}
	}
	return out, retryAfter, nil
}

func parseRetryAfter(v string, now time.Time) time.Duration {
	if v == "" {
		return 0
	}
	if s, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
		return time.Duration(s) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil {
		return t.Sub(now)
	}
	return 0
}

// allowed checks robots.txt for the URL's host, fetching it once per run.
func (c *Client) allowed(ctx context.Context, u *url.URL) (bool, error) {
	key := u.Scheme + "://" + strings.ToLower(u.Host)
	c.mu.Lock()
	r, ok := c.robots[key]
	c.mu.Unlock()
	if !ok {
		r = c.loadRobots(ctx, key)
		c.mu.Lock()
		c.robots[key] = r
		c.mu.Unlock()
	}
	path := u.EscapedPath()
	if path == "" {
		path = "/"
	}
	if u.RawQuery != "" {
		path += "?" + u.RawQuery
	}
	return r.Allowed(path), nil
}

// loadRobots follows RFC 9309: a 4xx answer means no restrictions; a 5xx or
// network failure means assume everything is disallowed for this run.
func (c *Client) loadRobots(ctx context.Context, origin string) *Robots {
	res, err := c.do(ctx, origin+"/robots.txt", false)
	if err != nil {
		return DisallowAll()
	}
	switch {
	case res.Status >= 200 && res.Status < 300:
		return ParseRobots(string(res.Body), "NiyamBot")
	case res.Status >= 400 && res.Status < 500:
		return AllowAll()
	default:
		return DisallowAll()
	}
}
