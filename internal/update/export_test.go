package update

import (
	"net/http"
	"time"
)

// NewCheckerFor is a checker for a test server: rt must trust its certificate.
func NewCheckerFor(url string, rt http.RoundTripper) *Checker { return newChecker(url, rt) }

// SetClock replaces the checker's clock.
func (c *Checker) SetClock(now func() time.Time) { c.now = now }

// SetTimeout replaces the checker's own timeout.
func (c *Checker) SetTimeout(d time.Duration) { c.timeout = d; c.client.Timeout = d }

// Transport is the round tripper the checker sends requests with.
func (c *Checker) Transport() http.RoundTripper { return c.client.Transport }
