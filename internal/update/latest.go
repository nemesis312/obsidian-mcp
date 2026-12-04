package update

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sync"
	"time"
)

const (
	latestURL = "https://api.github.com/repos/nemesis312/obsidian-mcp/releases/latest"
	// ReleasesURL is the page every report falls back to.
	ReleasesURL    = "https://github.com/nemesis312/obsidian-mcp/releases"
	userAgent      = "obsidian-mcp"
	maxBody        = 256 << 10
	maxHeaderBytes = 64 << 10
	maxTagBytes    = 64
	maxRedirects   = 3
	successTTL     = time.Hour
	failureTTL     = 5 * time.Minute
	defaultTimeout = 5 * time.Second
)

// releaseTagRE is the only shape accepted for the latest release: a plain
// stable version. Prerelease and build parts are free text and are refused.
var releaseTagRE = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)

// Latest is the newest release, with fields that passed validation.
type Latest struct {
	Version   string // canonical, "v2.0.1"
	URL       string // always ReleasesURL + "/tag/" + Version
	Published time.Time
}

// Short, fixed reasons: none names a host, an address or a header.
var (
	errTimeout     = errors.New("the request timed out")
	errCancelled   = errors.New("the request was cancelled")
	errRequest     = errors.New("the release server could not be reached")
	errRedirect    = errors.New("the release server redirected elsewhere")
	errRateLimit   = errors.New("the release server refused the request (rate limit)")
	errNoRelease   = errors.New("no release was found")
	errStatus      = errors.New("the release server answered with an unexpected status")
	errTooLarge    = errors.New("the release server answered with too much data")
	errBadBody     = errors.New("the release server answered with an unusable body")
	errBadVersion2 = errors.New("the release server named a version that is not valid")
)

// Checker asks GitHub for the latest release. It is safe for concurrent use,
// opens a connection only inside Latest, and keeps no goroutine and no idle
// connection between calls. Results, failures included, are cached.
type Checker struct {
	client  *http.Client
	url     string
	timeout time.Duration
	now     func() time.Time

	sem     chan struct{} // one fetch at a time; waiting honours the caller's context
	mu      sync.Mutex    // guards the cache below
	have    bool
	value   Latest
	err     error
	expires time.Time
}

// NewChecker returns a checker for the project's GitHub "latest release"
// endpoint. It has its own transport: TLS 1.2 or later, the proxy of the
// environment, no keep-alive.
//
// By default one request is bounded by 5 seconds. A caller that wants its own,
// shorter bound passes WithTimeout, so that the checker's deadline fires first
// and is cached like any other failure of the server. A bound that lives only
// in the caller's context is never cached.
func NewChecker(opts ...Option) *Checker {
	tr := &http.Transport{
		Proxy:                  http.ProxyFromEnvironment,
		TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout:    defaultTimeout,
		ResponseHeaderTimeout:  defaultTimeout,
		DisableKeepAlives:      true,
		MaxResponseHeaderBytes: maxHeaderBytes,
	}
	return newChecker(latestURL, tr, opts...)
}

// Option changes a Checker made by NewChecker.
type Option func(*Checker)

// WithTimeout bounds one request (and the wait for the response) by d.
func WithTimeout(d time.Duration) Option {
	return func(c *Checker) {
		if d > 0 {
			c.timeout = d
			c.client.Timeout = d
		}
	}
}

// WithEndpoint points the checker at another URL and transport. It exists for
// tests of callers; the package is internal, so it is not public surface.
func WithEndpoint(rawURL string, rt http.RoundTripper) Option {
	return func(c *Checker) {
		c.url = rawURL
		c.client.Transport = rt
	}
}

func newChecker(rawURL string, rt http.RoundTripper, opts ...Option) *Checker {
	c := &Checker{url: rawURL, timeout: defaultTimeout, now: time.Now, sem: make(chan struct{}, 1)}
	c.client = &http.Client{
		Transport: rt,
		Timeout:   defaultTimeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > maxRedirects {
				return errRedirect
			}
			host := ""
			if u, err := url.Parse(c.url); err == nil {
				host = u.Host
			}
			if req.URL.Scheme != "https" || req.URL.Host != host {
				return errRedirect
			}
			return nil
		},
	}
	for _, o := range opts {
		o(c)
	}
	return c
}

type releaseJSON struct {
	TagName     string `json:"tag_name"`
	PublishedAt string `json:"published_at"`
	Draft       bool   `json:"draft"`
	Prerelease  bool   `json:"prerelease"`
}

// Latest returns the newest release. A cached answer (1 hour for a success,
// 5 minutes for a failure) is returned without a request. The call ends with
// ctx or the checker's timeout, whichever comes first. The error text is short
// and names no host internals.
func (c *Checker) Latest(ctx context.Context) (Latest, error) {
	if v, err, ok := c.cached(); ok {
		return v, err
	}
	select {
	case c.sem <- struct{}{}:
		defer func() { <-c.sem }()
	case <-ctx.Done():
		return Latest{}, errCancelled
	}
	if err := ctx.Err(); err != nil {
		return Latest{}, errCancelled
	}
	if v, err, ok := c.cached(); ok { // another caller fetched while this one waited
		return v, err
	}
	v, err := c.fetch(ctx)
	if err != nil && (errors.Is(err, errCancelled) || ctx.Err() != nil) {
		// The caller gave up or its own deadline passed: that says nothing
		// about the server, so it is not cached.
		return Latest{}, errCancelled
	}
	ttl := successTTL
	if err != nil {
		ttl = failureTTL
	}
	c.mu.Lock()
	c.have, c.value, c.err, c.expires = true, v, err, c.now().Add(ttl)
	c.mu.Unlock()
	return v, err
}

func (c *Checker) cached() (Latest, error, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.have && c.now().Before(c.expires) {
		return c.value, c.err, true
	}
	return Latest{}, nil, false
}

func (c *Checker) fetch(ctx context.Context) (Latest, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url, nil)
	if err != nil {
		return Latest{}, errRequest
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", userAgent)
	resp, err := c.client.Do(req)
	if tr, ok := c.client.Transport.(interface{ CloseIdleConnections() }); ok {
		defer tr.CloseIdleConnections()
	}
	if err != nil {
		return Latest{}, classify(ctx, err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusOK:
	case resp.StatusCode == http.StatusNotFound:
		return Latest{}, errNoRelease
	case resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests:
		return Latest{}, errRateLimit
	default:
		return Latest{}, errStatus
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return Latest{}, classify(ctx, err)
	}
	if len(body) > maxBody {
		return Latest{}, errTooLarge
	}
	var r releaseJSON
	if err := json.Unmarshal(body, &r); err != nil {
		return Latest{}, errBadBody
	}
	return validate(r)
}

func classify(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, errRedirect):
		return errRedirect
	case errors.Is(ctx.Err(), context.DeadlineExceeded), errors.Is(err, context.DeadlineExceeded):
		// ctx covers both the caller's deadline and the checker's timeout.
		return errTimeout
	case errors.Is(ctx.Err(), context.Canceled), errors.Is(err, context.Canceled):
		return errCancelled
	}
	var ne interface{ Timeout() bool }
	if errors.As(err, &ne) && ne.Timeout() {
		return errTimeout
	}
	return errRequest
}

// validate keeps only fields that are safe to show: a plain stable version and
// a link built from it. html_url, the release name and the body, which anyone
// with write access could fill with text or links aimed at a model, are never
// trusted or decoded.
func validate(r releaseJSON) (Latest, error) {
	if r.Draft || r.Prerelease {
		return Latest{}, errNoRelease
	}
	if len(r.TagName) > maxTagBytes || !releaseTagRE.MatchString(r.TagName) {
		return Latest{}, errBadVersion2
	}
	out := Latest{Version: r.TagName, URL: ReleasesURL + "/tag/" + r.TagName}
	if t, err := time.Parse(time.RFC3339, r.PublishedAt); err == nil {
		out.Published = t
	}
	return out, nil
}

// Report is the outcome of comparing the running build with the latest release.
type Report struct {
	Current         Info
	Latest          string // "v2.0.1" or "unknown"
	UpdateAvailable *bool  // nil when it cannot be told
	ReleaseURL      string
	Reason          string // set when Latest is "unknown" or UpdateAvailable is nil
}

// Check compares cur with the latest release. It never fails: whatever goes
// wrong gives Latest "unknown" and a Reason. A development build, which has no
// version to compare, still gets the latest release but no verdict.
func Check(ctx context.Context, cur Info, c *Checker) Report {
	rep := Report{Current: cur, Latest: "unknown"}
	if c == nil {
		rep.Reason = "the update check is not available"
		return rep
	}
	l, err := c.Latest(ctx)
	if err != nil {
		rep.Reason = err.Error()
		return rep
	}
	rep.Latest, rep.ReleaseURL = l.Version, l.URL
	cmp, err := Compare(cur.Version, l.Version)
	if err != nil {
		rep.Reason = "this build has no release version to compare (development build)"
		return rep
	}
	up := cmp < 0
	rep.UpdateAvailable = &up
	return rep
}
