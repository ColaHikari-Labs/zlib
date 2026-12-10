package zlib

import (
	"errors"
	"fmt"
	"strings"
)

var (
	ErrLoginFailed    = errors.New("zlibrary: login failed")
	ErrNotLoggedIn    = errors.New("zlibrary: not logged in, call Login first")
	ErrNoDomain       = errors.New("zlibrary: no working domain found")
	ErrEmptyQuery     = errors.New("zlibrary: search query is empty")
	ErrNoID           = errors.New("zlibrary: no book ID provided")
	ErrInvalidProxy   = errors.New("zlibrary: proxy_list must be a non-empty slice")
	ErrParseFailed    = errors.New("zlibrary: failed to parse page")
	ErrSessionExpired = errors.New("zlibrary: session expired or revoked, log in again")
	ErrPhraseMinWords = errors.New("zlibrary: phrase search requires at least 2 words")
	ErrUnsupported    = errors.New("zlibrary: feature unavailable in EAPI")
	ErrDownloadFailed = errors.New("zlibrary: download failed")
	// ErrDailyLimit is returned when an account has spent its daily download
	// quota. The download pool answers it by retrying the same book with
	// another saved account.
	ErrDailyLimit = errors.New("zlibrary: no daily download quota left")
	// ErrSMTPSend wraps every failure to deliver a Send-to-Kindle email after
	// the message was built, so the CLI can show the SMTP cause verbatim.
	ErrSMTPSend = errors.New("zlibrary: smtp send failed")
	// ErrBotProtection is returned when an upstream anti-bot page is served
	// instead of the requested Z-Library response.
	ErrBotProtection = errors.New("zlibrary: blocked by anti-bot protection")
	// ErrRedirectLoop is returned when an upstream keeps redirecting a request
	// beyond the client's redirect limit.
	ErrRedirectLoop = errors.New("zlibrary: too many redirects")
	// ErrChallengeFailed is returned when the JS challenge could not be cleared
	// within the client's attempt budget.
	ErrChallengeFailed = errors.New("zlibrary: could not clear the browser challenge")
	// ErrMirrorUnverified is returned when a domain offered as a user mirror
	// does not itself answer as the Z-Library EAPI.
	ErrMirrorUnverified = errors.New("zlibrary: mirror did not answer as Z-Library")
	// ErrDomainPoolExhausted is returned when selecting a domain failed
	// because not one pool candidate answered as the Z-Library EAPI. It is a
	// statement about the whole pool, so only SelectDomain reports it: a
	// request that stopped at its attempt cap or retry budget has not tried
	// the rest of the pool and must not claim it is exhausted.
	ErrDomainPoolExhausted = errors.New("zlibrary: no domain in the pool answered")
	// ErrDomainRotationStopped is returned when a request stopped rotating at
	// the attempt cap or the retry budget while untried candidates remained.
	ErrDomainRotationStopped = errors.New("zlibrary: stopped rotating domains")
)

// BotProtectionError describes an anti-bot response returned by the upstream.
// It unwraps to ErrBotProtection so callers can classify it with errors.Is.
type BotProtectionError struct {
	StatusCode int
	URL        string
}

func (e *BotProtectionError) Error() string {
	return fmt.Sprintf("%s (HTTP %d) at %s", ErrBotProtection, e.StatusCode, e.URL)
}

func (e *BotProtectionError) Unwrap() error {
	return ErrBotProtection
}

// HTTPStatusError describes an unexpected non-success HTTP response.
type HTTPStatusError struct {
	StatusCode int
	URL        string
}

func (e *HTTPStatusError) Error() string {
	return fmt.Sprintf("zlibrary: unexpected HTTP status %d at %s", e.StatusCode, e.URL)
}

// DomainPoolExhaustedError reports a selection that found no usable candidate.
// Checks carries one result per pool member, in pool order.
type DomainPoolExhaustedError struct {
	Checks []DomainCheck
	// Cause is the context error, when the probe phase was cut short.
	Cause error
}

func (e *DomainPoolExhaustedError) Error() string {
	reasons := make([]string, 0, len(e.Checks))
	for _, check := range e.Checks {
		reasons = append(reasons, check.Domain+": "+string(domainReasonForCheck(check)))
	}
	message := ErrDomainPoolExhausted.Error() + ": the domain pool is exhausted"
	if len(reasons) > 0 {
		message += " (" + strings.Join(reasons, ", ") + ")"
	}
	return message + "; run `zlib doctor` to see which domains answer"
}

func (e *DomainPoolExhaustedError) Unwrap() []error {
	if e.Cause != nil {
		return []error{ErrDomainPoolExhausted, e.Cause}
	}
	return []error{ErrDomainPoolExhausted}
}

// DomainRotationStoppedError reports a request that ran out of attempts or
// retry time while pool members were still untried. It must not be confused
// with an exhausted pool: most of the pool may still answer, and saying so
// would send the user to `zlib doctor` only to see them listed as reachable.
type DomainRotationStoppedError struct {
	// Tried is how many candidates this request attempted.
	Tried int
	// Total is how many candidates were ranked for it.
	Total int
	// Untried holds the hosts this request did not attempt, without scheme.
	Untried []string
	// Cause is the last attempt's failure.
	Cause error
}

func (e *DomainRotationStoppedError) Error() string {
	message := fmt.Sprintf("%s: tried %d of %d candidate domains", ErrDomainRotationStopped, e.Tried, e.Total)
	if len(e.Untried) > 0 {
		message += "; not tried: " + strings.Join(e.Untried, ", ")
	}
	if e.Cause != nil {
		message += "; last failure: " + e.Cause.Error()
	}
	return message + ". Run `zlib doctor` to see which of the remaining domains answer"
}

func (e *DomainRotationStoppedError) Unwrap() []error {
	if e.Cause != nil {
		return []error{ErrDomainRotationStopped, e.Cause}
	}
	return []error{ErrDomainRotationStopped}
}
