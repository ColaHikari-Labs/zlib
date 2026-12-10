package zlib

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A download the mirror answers with a failure is the mirror's fault, so the
// pool remembers to try it later.
func TestDownloadFailureDemotesTheMirror(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()

	c := loggedInClient()
	c.SetDomain(server.URL)
	var hooks []string
	c.SetDomainFailureHook(func(host string, at time.Time) { hooks = append(hooks, host) })

	_, err := c.Download(server.URL+"/dl", t.TempDir(), nil)
	if !errors.Is(err, ErrDownloadFailed) {
		t.Fatalf("Download() error = %v, want ErrDownloadFailed", err)
	}
	marks := c.DomainDemotions()
	if len(marks) != 1 {
		t.Fatalf("marks = %v, want exactly one", marks)
	}
	if _, ok := marks[domainHost(server.URL)]; !ok {
		t.Errorf("marks = %v, want %q", marks, domainHost(server.URL))
	}
	if len(hooks) != 1 || hooks[0] != domainHost(server.URL) {
		t.Errorf("hook calls = %v, want the mirror host once", hooks)
	}
}

// A local file error says nothing about the mirror, so it demotes nothing.
func TestLocalWriteErrorDoesNotDemoteTheMirror(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Disposition", `attachment; filename="book.epub"`)
		_, _ = w.Write([]byte("book body"))
	}))
	defer server.Close()

	blocked := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(blocked, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	c := loggedInClient()
	c.SetDomain(server.URL)
	_, err := c.Download(server.URL+"/dl", blocked, nil)
	if err == nil {
		t.Fatal("Download() succeeded into a file")
	}
	if marks := c.DomainDemotions(); len(marks) != 0 {
		t.Fatalf("marks = %v, want none for a local write error", marks)
	}
}

// startHangingBody answers 200 and sends a few bytes, then keeps the stream
// open until the request ends or the test closes done. A test that lowers the
// stall timeout gets a stalled body; anything else ends when the client gives
// up.
func startHangingBody(t *testing.T) (*httptest.Server, chan struct{}) {
	t.Helper()
	done := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Disposition", `attachment; filename="book.epub"`)
		w.Header().Set("Content-Length", "1000")
		_, _ = w.Write(make([]byte, 4))
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		select {
		case <-r.Context().Done():
		case <-done:
		}
	}))
	t.Cleanup(func() {
		close(done)
		server.Close()
	})
	return server, done
}

// A mirror whose body goes silent demotes itself: the stall is the stream's
// fault, not the caller's.
func TestStalledBodyDemotesTheMirror(t *testing.T) {
	setStallTimeout(t, 80*time.Millisecond)
	server, _ := startHangingBody(t)

	c := loggedInClient()
	c.SetDomain(server.URL)
	_, err := c.Download(server.URL+"/dl", t.TempDir(), nil)
	if !errors.Is(err, ErrDownloadFailed) {
		t.Fatalf("Download() error = %v, want ErrDownloadFailed", err)
	}
	if marks := c.DomainDemotions(); len(marks) != 1 {
		t.Fatalf("marks = %v, want one for a stalled body", marks)
	}
}

// A caller that cancels stops its own transfer. The mirror answered, so it is
// not demoted and the failure reads as the cancellation it is.
func TestCallerCancelDoesNotDemoteTheMirror(t *testing.T) {
	setStallTimeout(t, 5*time.Second)
	server, _ := startHangingBody(t)

	c := loggedInClient()
	c.SetDomain(server.URL)
	ctx, cancel := context.WithCancel(t.Context())
	go func() {
		time.Sleep(80 * time.Millisecond)
		cancel()
	}()

	_, err := c.DownloadWithContext(ctx, server.URL+"/dl", t.TempDir(), nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("DownloadWithContext() error = %v, want the cancellation", err)
	}
	if marks := c.DomainDemotions(); len(marks) != 0 {
		t.Fatalf("marks = %v, want none after a caller cancel", marks)
	}
}

// One client keeps its learning: the first download marks a mirror, and the
// second asks the pool, which now puts the unmarked candidate first.
func TestOneClientPrefersAnUnmarkedCandidateAfterAFailure(t *testing.T) {
	broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer broken.Close()
	good, _ := downloadServer(t, 0, 0)

	c := loggedInClient()
	c.SetDomainPool([]string{broken.URL, good.URL})
	c.SetDomain(broken.URL)

	dir := t.TempDir()
	if _, err := c.Download(broken.URL+"/dl", dir, nil); !errors.Is(err, ErrDownloadFailed) {
		t.Fatalf("first Download() error = %v, want ErrDownloadFailed", err)
	}
	candidates := c.rotationCandidates()
	if len(candidates) == 0 || candidates[0] != good.URL {
		t.Fatalf("rotationCandidates() = %v, want the unmarked %q first", candidates, good.URL)
	}

	c.SetDomain(candidates[0])
	if _, err := c.Download(good.URL+"/dl", dir, nil); err != nil {
		t.Fatalf("second Download() error = %v", err)
	}
}

// The mirror's next successful download clears its mark, in the snapshot the
// ranking reads and through the hook that persists it.
func TestSuccessfulDownloadClearsTheMark(t *testing.T) {
	server, _ := downloadServer(t, 0, 0)

	c := loggedInClient()
	c.SetDomain(server.URL)
	host := domainHost(server.URL)
	c.DemoteDomain(host)

	var cleared []time.Time
	c.SetDomainFailureHook(func(got string, at time.Time) {
		if got == host {
			cleared = append(cleared, at)
		}
	})

	if _, err := c.Download(server.URL+"/dl", t.TempDir(), nil); err != nil {
		t.Fatalf("Download() error = %v", err)
	}
	if marks := c.DomainDemotions(); len(marks) != 0 {
		t.Fatalf("marks = %v, want the mark gone", marks)
	}
	if len(cleared) != 1 || !cleared[0].IsZero() {
		t.Errorf("hook calls = %v, want one clear (zero time)", cleared)
	}
}

// Nine ranks place every candidate: an unmarked mirror of any kind beats a
// marked one, and a candidate that failed in this run comes last.
func TestRankDomainCandidatesOrdersTheNineRanks(t *testing.T) {
	usable := DomainCheck{Status: DomainStatusHealthy, ZLibEAPI: true}
	unusable := DomainCheck{Status: DomainStatusDiamWallBlocked}
	now := time.Now()
	demoted := map[string]time.Time{
		"demoted-current.example":  now,
		"demoted-usable.example":   now,
		"demoted-unprobed.example": now,
		"demoted-unusable.example": now,
	}
	checks := map[string]DomainCheck{
		"https://unmarked-usable.example":   usable,
		"https://unmarked-unusable.example": unusable,
		"https://demoted-usable.example":    usable,
		"https://demoted-unusable.example":  unusable,
	}
	pool := []string{
		"https://failed.example",
		"https://demoted-unusable.example",
		"https://unmarked-unusable.example",
		"https://demoted-unprobed.example",
		"https://demoted-usable.example",
		"https://unmarked-unprobed.example",
		"https://unmarked-usable.example",
		"https://unmarked-current.example",
	}

	got := rankDomainCandidates(pool, "https://unmarked-current.example", checks,
		map[string]bool{"https://failed.example": true}, demoted)
	want := []string{
		"https://unmarked-current.example",  // 0 unmarked current
		"https://unmarked-usable.example",   // 1 unmarked usable
		"https://unmarked-unprobed.example", // 2 unmarked unprobed
		"https://demoted-usable.example",    // 4 demoted usable
		"https://demoted-unprobed.example",  // 5 demoted unprobed
		"https://unmarked-unusable.example", // 6 unmarked unusable
		"https://demoted-unusable.example",  // 7 demoted unusable
		"https://failed.example",            // 8 failed in this run
	}
	if len(got) != len(want) {
		t.Fatalf("ranked %d candidates, want %d: %v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("rank %d = %q, want %q\nall: %v", i, got[i], want[i], got)
		}
	}

	// Rank 3 is the current domain when a failed download marks it: every
	// unmarked candidate still goes first, and it beats a demoted usable one.
	next := rankDomainCandidates(
		[]string{"https://demoted-usable.example", "https://unmarked-usable.example", "https://demoted-current.example"},
		"https://demoted-current.example", checks, nil, demoted)
	wantNext := []string{
		"https://unmarked-usable.example", // 1 unmarked usable
		"https://demoted-current.example", // 3 demoted current
		"https://demoted-usable.example",  // 4 demoted usable
	}
	for i := range wantNext {
		if next[i] != wantNext[i] {
			t.Fatalf("rank %d = %q, want %q\nall: %v", i, next[i], wantNext[i], next)
		}
	}
}

// A stream that opens says the mirror accepted the request, not that it will
// deliver: reading it to the end must leave an existing mark alone.
func TestReadingAStreamKeepsTheDemotion(t *testing.T) {
	server, _ := downloadServer(t, 0, 0)

	c := loggedInClient()
	c.SetDomain(server.URL)
	host := domainHost(server.URL)
	c.DemoteDomain(host)

	stream, err := c.OpenDownload(context.Background(), server.URL+"/dl")
	if err != nil {
		t.Fatalf("OpenDownload() error = %v", err)
	}
	body, err := io.ReadAll(stream.Body)
	if err != nil {
		t.Fatalf("read stream = %v", err)
	}
	if closeErr := stream.Body.Close(); closeErr != nil {
		t.Fatalf("close stream = %v", closeErr)
	}
	if string(body) != "book body" {
		t.Fatalf("stream body = %q, want the served file", body)
	}
	if marks := c.DomainDemotions(); len(marks) != 1 {
		t.Fatalf("marks = %v, want the mark kept after an open stream", marks)
	}
}
