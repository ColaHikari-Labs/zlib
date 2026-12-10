package zlib

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// eapiAnswer is the body a test origin returns for a saved-books call.
const eapiAnswer = `{"success":1,"books":[]}`

// eapiServer is a test origin that answers EAPI calls and counts them.
type eapiServer struct {
	*httptest.Server
	hits atomic.Int32
}

func newEAPIServer(t *testing.T, body string) *eapiServer {
	t.Helper()
	server := &eapiServer{}
	server.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		server.hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, body)
	}))
	t.Cleanup(server.Close)
	return server
}

// deadOrigin is an origin that refuses connections: its listener is closed and
// its URL kept, so a request to it fails as a transport error at once.
func deadOrigin(t *testing.T) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	origin := server.URL
	server.Close()
	return origin
}

// hangingOrigin is an origin that accepts a request and never answers.
func hangingOrigin(t *testing.T) string {
	t.Helper()
	done := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		select {
		case <-done:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(func() {
		close(done)
		server.Close()
	})
	return server.URL
}

func automaticClient(t *testing.T, current string, pool []string) *Client {
	t.Helper()
	c := NewClient()
	c.SetDomain(current)
	c.SetDomainPool(pool)
	c.SetAutomaticDomain(true)
	return c
}

func TestEAPIFailureIsRetryable(t *testing.T) {
	tests := []struct {
		name    string
		outcome eapiOutcome
		want    bool
	}{
		{
			name:    "transport error",
			outcome: eapiOutcome{Err: errors.New("dial tcp: connection refused")},
			want:    true,
		},
		{
			name:    "anti-bot answer",
			outcome: eapiOutcome{Status: http.StatusForbidden, Err: &BotProtectionError{StatusCode: 517}},
			want:    true,
		},
		{
			name:    "unavailable without an envelope",
			outcome: eapiOutcome{Status: http.StatusServiceUnavailable, Err: &HTTPStatusError{StatusCode: http.StatusServiceUnavailable}},
			want:    true,
		},
		{
			name:    "gateway timeout",
			outcome: eapiOutcome{Status: http.StatusGatewayTimeout, Err: &HTTPStatusError{StatusCode: http.StatusGatewayTimeout}},
			want:    true,
		},
		{
			name:    "unavailable with an EAPI envelope",
			outcome: eapiOutcome{Status: http.StatusServiceUnavailable, Body: []byte(`{"success":0,"error":"busy"}`)},
			want:    false,
		},
		{
			name:    "expired session",
			outcome: eapiOutcome{Status: http.StatusBadRequest, Body: []byte(`{"success":0,"error":"Invalid credentials"}`), Err: ErrSessionExpired},
			want:    false,
		},
		{
			name:    "daily limit",
			outcome: eapiOutcome{Status: http.StatusForbidden, Err: dailyLimitError{message: "daily limit reached"}},
			want:    false,
		},
		{
			name:    "login failure",
			outcome: eapiOutcome{Status: http.StatusBadRequest, Err: ErrLoginFailed},
			want:    false,
		},
		{
			name:    "not found",
			outcome: eapiOutcome{Status: http.StatusNotFound, Err: &HTTPStatusError{StatusCode: http.StatusNotFound}},
			want:    false,
		},
		{
			name:    "bad request",
			outcome: eapiOutcome{Status: http.StatusBadRequest, Err: &HTTPStatusError{StatusCode: http.StatusBadRequest}},
			want:    false,
		},
		{
			name:    "success",
			outcome: eapiOutcome{Status: http.StatusOK, Body: []byte(eapiAnswer)},
			want:    false,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := test.outcome.retryable(); got != test.want {
				t.Errorf("retryable() = %v, want %v", got, test.want)
			}
		})
	}
}

func TestRotateMovesToTheNextDomain(t *testing.T) {
	first := deadOrigin(t)
	second := newEAPIServer(t, eapiAnswer)
	c := automaticClient(t, first, []string{first, second.URL})

	if _, err := c.searchEAPI("go", 1, 10, nil); err != nil {
		t.Fatalf("searchEAPI() error = %v", err)
	}
	if got := c.Domain(); got != second.URL {
		t.Errorf("Domain() = %q, want the answering origin %q", got, second.URL)
	}
	if second.hits.Load() != 1 {
		t.Errorf("second origin hit %d times, want 1", second.hits.Load())
	}
}

func TestRotateStopsAfterThreeOfFourteen(t *testing.T) {
	pool := make([]string, 0, 14)
	for range 14 {
		pool = append(pool, deadOrigin(t))
	}
	c := automaticClient(t, pool[0], pool)

	_, err := c.searchEAPI("go", 1, 10, nil)
	if err == nil {
		t.Fatal("searchEAPI() error = nil, want a stopped rotation")
	}
	if errors.Is(err, ErrDomainPoolExhausted) {
		t.Errorf("error = %v, want no pool-exhausted claim from a request", err)
	}
	if !errors.Is(err, ErrDomainRotationStopped) {
		t.Fatalf("error = %v, want ErrDomainRotationStopped", err)
	}
	message := err.Error()
	for _, want := range []string{"3", "14"} {
		if !strings.Contains(message, want) {
			t.Errorf("error = %q, want it to mention %q", message, want)
		}
	}
	// The fourth candidate onward was never tried, and the message has to name
	// them so the user knows what is left.
	for _, domain := range pool[3:] {
		if !strings.Contains(message, domainHost(domain)) {
			t.Errorf("error = %q, want the untried host %q", message, domainHost(domain))
		}
	}
}

func TestRotateStaysWithinItsBudget(t *testing.T) {
	first := deadOrigin(t)
	pool := []string{first, hangingOrigin(t), hangingOrigin(t), hangingOrigin(t)}
	c := automaticClient(t, pool[0], pool)
	c.rotateAttemptTimeout = 50 * time.Millisecond
	c.rotateBudget = 70 * time.Millisecond

	started := time.Now()
	_, err := c.searchEAPI("go", 1, 10, nil)
	elapsed := time.Since(started)
	if !errors.Is(err, ErrDomainRotationStopped) {
		t.Fatalf("error = %v, want ErrDomainRotationStopped", err)
	}
	// Every retry hangs, so only the budget can end the loop. The initial
	// 180s client timeout is never reached.
	if elapsed > 2*time.Second {
		t.Errorf("rotation took %v, want it bounded by the budget", elapsed)
	}
}

func TestRotateSkipsADomainThatAlreadyFailed(t *testing.T) {
	refusing := newEAPIServer(t, `{"success":0,"error":"down"}`)
	refusing.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		refusing.hits.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
		fmt.Fprint(w, "no envelope")
	})
	working := newEAPIServer(t, eapiAnswer)
	c := automaticClient(t, refusing.URL, []string{refusing.URL, working.URL})

	for range 2 {
		if _, err := c.searchEAPI("go", 1, 10, nil); err != nil {
			t.Fatalf("searchEAPI() error = %v", err)
		}
	}
	if hits := refusing.hits.Load(); hits != 1 {
		t.Errorf("refusing origin hit %d times, want 1 for the whole run", hits)
	}
	if hits := working.hits.Load(); hits != 2 {
		t.Errorf("working origin hit %d times, want 2", hits)
	}
}

func TestNoRotateOnAnAnswerOnlyTheAccountCanFix(t *testing.T) {
	tests := []struct {
		name   string
		status int
		body   string
	}{
		{name: "expired session", status: http.StatusBadRequest, body: `{"success":0,"error":"Invalid credentials"}`},
		{name: "daily limit", status: http.StatusForbidden, body: `{"success":0,"error":"daily limit reached"}`},
		{name: "not found", status: http.StatusNotFound, body: `{"success":0,"error":"not found"}`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			answering := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(test.status)
				fmt.Fprint(w, test.body)
			}))
			defer answering.Close()
			second := newEAPIServer(t, eapiAnswer)
			c := automaticClient(t, answering.URL, []string{answering.URL, second.URL})
			c.SetCookies(map[string]string{"remix_userid": "1", "remix_userkey": "key"})

			if _, err := c.searchEAPI("go", 1, 10, nil); err == nil {
				t.Fatal("searchEAPI() error = nil, want the server's answer")
			}
			if hits := second.hits.Load(); hits != 0 {
				t.Errorf("second origin hit %d times, want 0: another domain cannot fix this", hits)
			}
		})
	}
}

func TestNoRotateAfterAPartialDownload(t *testing.T) {
	var requests atomic.Int32
	partial := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Length", "1000")
		_, _ = w.Write(make([]byte, 10))
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		panic(http.ErrAbortHandler)
	}))
	defer partial.Close()
	second := newEAPIServer(t, eapiAnswer)
	c := automaticClient(t, partial.URL, []string{partial.URL, second.URL})
	c.SetCookies(map[string]string{"remix_userid": "1", "remix_userkey": "key"})

	dest := t.TempDir()
	_, err := c.DownloadWithContext(context.Background(), partial.URL+"/file", dest, nil)
	if err == nil {
		t.Fatal("DownloadWithContext() error = nil, want the broken stream reported")
	}
	if hits := second.hits.Load(); hits != 0 {
		t.Errorf("second origin hit %d times, want 0: a download never restarts elsewhere", hits)
	}
	// The stream broke after bytes reached the caller, so even the same origin
	// must not be asked again: a restart would duplicate the partial file.
	if got := requests.Load(); got != 1 {
		t.Errorf("download origin received %d requests, want 1", got)
	}
	if got := c.Domain(); got != partial.URL {
		t.Errorf("Domain() = %q, want the download origin %q", got, partial.URL)
	}
}
