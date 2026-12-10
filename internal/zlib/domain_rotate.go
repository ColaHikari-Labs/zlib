package zlib

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
)

const (
	// domainRotateDomains caps how many domains one request may try.
	domainRotateDomains = 3
	// domainRotateAttemptTimeout caps each retry, never the initial attempt: a
	// slow but working EAPI is not a failure, and a clock started at the initial
	// attempt would be spent by exactly the timeout it exists to escape.
	domainRotateAttemptTimeout = 10 * time.Second
	// domainRotateBudget bounds the time one request spends retrying, counted
	// from the first retry.
	domainRotateBudget = 20 * time.Second
)

// eapiOutcome is what one EAPI attempt produced, for the rotation decision.
type eapiOutcome struct {
	Status int
	Header http.Header
	Body   []byte
	Err    error
}

// retryable reports whether another domain might answer where this attempt
// failed. A transport error, an anti-bot answer and a retryable 5xx rotate; an
// account or request answer does not, because another domain would repeat it.
// A 5xx that carried an EAPI envelope is not an error here at all: the caller
// gets the server's message, so only an envelope-less 5xx is retryable.
func (o eapiOutcome) retryable() bool {
	if o.Err == nil {
		return false
	}
	if errors.Is(o.Err, ErrSessionExpired) || errors.Is(o.Err, ErrDailyLimit) || errors.Is(o.Err, ErrLoginFailed) {
		return false
	}
	var blocked *BotProtectionError
	if errors.As(o.Err, &blocked) {
		return true
	}
	var statusErr *HTTPStatusError
	if errors.As(o.Err, &statusErr) {
		return retryableEAPIStatus(statusErr.StatusCode)
	}
	// Anything else this far came from httpClient.Do: no response at all.
	return true
}

// retryableEAPIStatus reports whether a gateway-level status means this domain
// is having trouble rather than the request being wrong.
func retryableEAPIStatus(status int) bool {
	switch status {
	case http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	}
	return false
}

// SetDomainPool replaces the candidates rotation may use, in the order the
// caller ranked them. The pool is normally KnownDomains().
func (c *Client) SetDomainPool(pool []string) {
	c.domainsMu.Lock()
	defer c.domainsMu.Unlock()
	c.domainPool = normalizeDomainPool(pool)
}

// DomainFailureHook persists a mirror demotion: at zero means the mark was
// cleared. The CLI writes it to config.json so the next run orders the pool
// the same way.
type DomainFailureHook func(host string, at time.Time)

// SetDomainFailureHook installs the persistence hook. Without one the marks
// live only as long as the client.
func (c *Client) SetDomainFailureHook(hook DomainFailureHook) {
	c.domainsMu.Lock()
	defer c.domainsMu.Unlock()
	c.domainFailureHook = hook
}

// SetDomainDemotions replaces the demotion snapshot the pool ranking reads.
// Only a mark younger than domainDemotionTTL orders anything.
func (c *Client) SetDomainDemotions(marks map[string]time.Time) {
	c.domainsMu.Lock()
	defer c.domainsMu.Unlock()
	c.domainDemotions = make(map[string]time.Time, len(marks))
	for host, at := range marks {
		c.domainDemotions[host] = at
	}
}

// DomainDemotions copies the current snapshot, so a caller can persist it
// without holding the lock.
func (c *Client) DomainDemotions() map[string]time.Time {
	c.domainsMu.Lock()
	defer c.domainsMu.Unlock()
	marks := make(map[string]time.Time, len(c.domainDemotions))
	for host, at := range c.domainDemotions {
		marks[host] = at
	}
	return marks
}

// DemoteDomain records that a download through host failed now, and hands the
// mark to the hook. It only orders the pool: the host stays a candidate.
func (c *Client) DemoteDomain(host string) {
	host = strings.TrimSpace(host)
	if host == "" {
		return
	}
	at := time.Now()
	c.domainsMu.Lock()
	if c.domainDemotions == nil {
		c.domainDemotions = make(map[string]time.Time)
	}
	c.domainDemotions[host] = at
	hook := c.domainFailureHook
	c.domainsMu.Unlock()
	if hook != nil {
		hook(host, at)
	}
}

// ClearDomainDemotion forgets a host's mark after a successful download.
func (c *Client) ClearDomainDemotion(host string) {
	host = strings.TrimSpace(host)
	if host == "" {
		return
	}
	c.domainsMu.Lock()
	delete(c.domainDemotions, host)
	hook := c.domainFailureHook
	c.domainsMu.Unlock()
	if hook != nil {
		hook(host, time.Time{})
	}
}

// SetDomainChecks records the last probe's results, so rotation prefers the
// candidates that answered.
func (c *Client) SetDomainChecks(checks []DomainCheck) {
	c.domainsMu.Lock()
	defer c.domainsMu.Unlock()
	c.domainChecks = make(map[string]DomainCheck, len(checks))
	for _, check := range checks {
		c.domainChecks[normalizeDomain(check.Domain)] = check
	}
}

// rotationCandidates is the ordered list of domains one request may try: the
// current domain first (unless it already failed in this run), then the pool
// ranked for this run.
func (c *Client) rotationCandidates() []string {
	current := c.Domain()
	c.domainsMu.Lock()
	pool := slices.Clone(c.domainPool)
	checks := make(map[string]DomainCheck, len(c.domainChecks))
	for domain, check := range c.domainChecks {
		checks[domain] = check
	}
	failed := make(map[string]bool, len(c.domainFailed))
	for domain, marked := range c.domainFailed {
		if marked {
			failed[domain] = true
		}
	}
	demotions := make(map[string]time.Time, len(c.domainDemotions))
	for host, at := range c.domainDemotions {
		demotions[host] = at
	}
	c.domainsMu.Unlock()

	ranked := rankDomainCandidates(pool, current, checks, failed, demotions)
	if current == "" || slices.Contains(ranked, current) || failed[current] {
		return ranked
	}
	// A configured domain outside the pool still gets its attempt: it is what
	// the caller asked for. Rotation continues in the pool.
	return append([]string{current}, ranked...)
}

// markDomainAnswered records the origin that served a successful attempt.
// Settling a run reads it instead of the current domain, which a failed
// attempt may have moved to a candidate that never answered.
func (c *Client) markDomainAnswered(domain string) {
	domain = normalizeDomain(domain)
	if domain == "" {
		return
	}
	c.domainMu.Lock()
	c.answered = domain
	c.domainMu.Unlock()
}

// AnsweredDomain is the origin that last served a successful request for this
// client, empty when none has. A settle remembers it, so a rotation that
// answered is saved and a run that only failed writes nothing.
func (c *Client) AnsweredDomain() string {
	c.domainMu.RLock()
	defer c.domainMu.RUnlock()
	return c.answered
}

// markDomainFailed records a domain that failed for a reason another domain
// could fix, so no later request in this run spends an attempt on it first.
func (c *Client) markDomainFailed(domain string) {
	domain = normalizeDomain(domain)
	if domain == "" {
		return
	}
	c.domainsMu.Lock()
	defer c.domainsMu.Unlock()
	if c.domainFailed == nil {
		c.domainFailed = make(map[string]bool)
	}
	c.domainFailed[domain] = true
}

// resetDomainFailures forgets the run's failures, for a caller that starts a
// new unit of work with the same client.
func (c *Client) resetDomainFailures() {
	c.domainsMu.Lock()
	defer c.domainsMu.Unlock()
	c.domainFailed = make(map[string]bool)
}

// rotationLimit is how many of candidates one request may try.
func (c *Client) rotationLimit(total int) int {
	if total > domainRotateDomains {
		return domainRotateDomains
	}
	return total
}

// rotationAttemptTimeout and rotationBudget read the per-client values tests
// lower; production never sets them.
func (c *Client) rotationAttemptTimeout() time.Duration {
	c.domainsMu.Lock()
	defer c.domainsMu.Unlock()
	if c.rotateAttemptTimeout > 0 {
		return c.rotateAttemptTimeout
	}
	return domainRotateAttemptTimeout
}

func (c *Client) rotationBudget() time.Duration {
	c.domainsMu.Lock()
	defer c.domainsMu.Unlock()
	if c.rotateBudget > 0 {
		return c.rotateBudget
	}
	return domainRotateBudget
}

// rotate attempts runs f for each candidate in order within the rotation
// bounds. It returns the first success, or the last failure when rotation ran
// out of candidates, or a DomainRotationStoppedError when untried candidates
// remained: only that message may invite the user to look at the rest of the
// pool.
func (c *Client) rotate(ctx context.Context, candidates []string, attempt func(ctx context.Context, domain string) eapiOutcome) ([]byte, error) {
	limit := c.rotationLimit(len(candidates))
	var (
		last    eapiOutcome
		started time.Time
		tried   int
	)
	for index := 0; index < limit; index++ {
		domain := candidates[index]
		attemptCtx, cancel := ctx, context.CancelFunc(func() {})
		if index > 0 {
			if started.IsZero() {
				started = time.Now()
			}
			remaining := c.rotationBudget() - time.Since(started)
			if remaining <= 0 {
				break
			}
			timeout := c.rotationAttemptTimeout()
			if remaining < timeout {
				timeout = remaining
			}
			attemptCtx, cancel = context.WithTimeout(ctx, timeout)
		}
		// Point the client, and the cookie jar with it, at the candidate. The
		// first candidate is normally already the current domain, but a domain
		// that failed earlier in the run ranked below another one.
		if domain != c.Domain() {
			c.SetDomain(domain)
		}
		outcome := attempt(attemptCtx, domain)
		cancel()
		tried++
		if outcome.Err == nil {
			// Remember the origin that answered, not the one the client sits
			// on: a later failed attempt moves the client off this domain.
			c.markDomainAnswered(domain)
			return outcome.Body, nil
		}
		last = outcome
		if !outcome.retryable() || ctx.Err() != nil {
			return nil, outcome.Err
		}
		c.markDomainFailed(domain)
	}

	if tried < len(candidates) && len(candidates) > 1 {
		untried := make([]string, 0, len(candidates)-tried)
		for _, domain := range candidates[tried:] {
			untried = append(untried, domainHost(domain))
		}
		return nil, &DomainRotationStoppedError{
			Tried:   tried,
			Total:   len(candidates),
			Untried: untried,
			Cause:   last.Err,
		}
	}
	if last.Err != nil {
		return nil, last.Err
	}
	// No candidate at all: no domain is configured, which is not a statement
	// about a pool that was never probed.
	return nil, fmt.Errorf("%w: no domain is configured", ErrNoDomain)
}
