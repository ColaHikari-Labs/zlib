package zlib

import (
	"context"
	"errors"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// The ranker only ever reorders what it was given. A caller that passes
// KnownDomains() gets exactly those origins, never the remembered domain when
// it is not one of them and never a host a probe result mentions.
func TestRankDomainCandidatesUsesOnlyThePool(t *testing.T) {
	pool := KnownDomains()
	got := rankDomainCandidates(pool, "", nil, nil, nil)
	if !slices.Equal(got, pool) {
		t.Fatalf("rankDomainCandidates() = %v, want pool order %v", got, pool)
	}

	checks := map[string]DomainCheck{
		"https://outside.example": {Domain: "https://outside.example", Status: DomainStatusHealthy, ZLibEAPI: true},
	}
	got = rankDomainCandidates(pool[:2], "https://outside.example", checks, map[string]bool{"https://outside.example": true}, nil)
	if !slices.Equal(got, pool[:2]) {
		t.Fatalf("rankDomainCandidates() = %v, want only the two pool members %v", got, pool[:2])
	}
}

// A candidate that answered as the EAPI comes before candidates that were not
// probed, and the current domain comes before all of them.
func TestRankDomainCandidatesPutsHealthyFirstAndTheCurrentDomainBeforeThat(t *testing.T) {
	pool := []string{"https://a.example", "https://b.example", "https://c.example", "https://d.example"}
	checks := map[string]DomainCheck{
		"https://a.example": {Domain: "https://a.example", Status: DomainStatusNetworkError},
		"https://c.example": {Domain: "https://c.example", Status: DomainStatusHealthy, ZLibEAPI: true},
	}
	got := rankDomainCandidates(pool, "", checks, nil, nil)
	want := []string{"https://c.example", "https://b.example", "https://d.example", "https://a.example"}
	if !slices.Equal(got, want) {
		t.Fatalf("rankDomainCandidates() = %v, want %v", got, want)
	}

	got = rankDomainCandidates(pool, "https://b.example", checks, nil, nil)
	want = []string{"https://b.example", "https://c.example", "https://d.example", "https://a.example"}
	if !slices.Equal(got, want) {
		t.Fatalf("rankDomainCandidates() with a current domain = %v, want %v", got, want)
	}
}

// A domain that already failed in this run goes last, so a dead mirror costs one
// attempt per run rather than one per request.
func TestRankDomainCandidatesMovesFailedDomainsLast(t *testing.T) {
	pool := []string{"https://a.example", "https://b.example", "https://c.example"}
	got := rankDomainCandidates(pool, "https://a.example", nil, map[string]bool{"https://a.example": true}, nil)
	want := []string{"https://b.example", "https://c.example", "https://a.example"}
	if !slices.Equal(got, want) {
		t.Fatalf("rankDomainCandidates() = %v, want %v", got, want)
	}
}

// A usable check means healthy and confirmed as the Z-Library EAPI: a host that
// answers 200 with other JSON is not usable.
func TestDomainCheckUsableRequiresTheZLibraryEAPI(t *testing.T) {
	healthy := DomainCheck{Domain: "https://a.example", Status: DomainStatusHealthy}
	if DomainCheckUsable(healthy) {
		t.Error("a healthy host that is not the Z-Library EAPI counts as usable")
	}
	healthy.ZLibEAPI = true
	if !DomainCheckUsable(healthy) {
		t.Error("a healthy Z-Library host does not count as usable")
	}
	for _, status := range []DomainStatus{DomainStatusChallenged, DomainStatusDiamWallBlocked, DomainStatusHTTPError, DomainStatusNetworkError, DomainStatusInvalidDomain, DomainStatusRedirectLoop} {
		check := DomainCheck{Domain: "https://a.example", Status: status, ZLibEAPI: true}
		if DomainCheckUsable(check) {
			t.Errorf("a %s host counts as usable", status)
		}
	}
}

func TestDomainReasonForCheckNamesEachFailure(t *testing.T) {
	tests := []struct {
		check DomainCheck
		want  DomainReason
	}{
		{DomainCheck{Status: DomainStatusHealthy, ZLibEAPI: true}, DomainReasonReachable},
		{DomainCheck{Status: DomainStatusHealthy}, DomainReasonNotZLibEAPI},
		{DomainCheck{Status: DomainStatusHTTPError, HTTPStatus: 503}, "HTTP 503"},
		{DomainCheck{Status: DomainStatusHTTPError, Detail: "EAPI returned non-JSON content"}, DomainReasonNotZLibEAPI},
		{DomainCheck{Status: DomainStatusChallenged}, DomainReasonChallenge},
		{DomainCheck{Status: DomainStatusDiamWallBlocked}, DomainReasonAntiBot},
		{DomainCheck{Status: DomainStatusNetworkError}, DomainReasonUnreachable},
		{DomainCheck{Status: DomainStatusInvalidDomain}, DomainReasonUnreachable},
		{DomainCheck{Status: DomainStatusRedirectLoop}, DomainReasonUnreachable},
	}
	for _, tt := range tests {
		if got := DomainReasonForCheck(tt.check); got != tt.want {
			t.Errorf("DomainReasonForCheck(%+v) = %q, want %q", tt.check, got, tt.want)
		}
	}
}

// probeRecorder is a fake probe: it starts a goroutine per candidate, waits
// until every one has started, then reports the scheduled results. Waiting for
// every goroutine to start is what proves the probe is concurrent rather than a
// sequential walk of the pool.
type probeRecorder struct {
	calls   int32
	started int32
	results map[int]DomainCheck
	block   bool
}

func (p *probeRecorder) probe(ctx context.Context, domains []string, each func(index int, check DomainCheck)) {
	atomic.AddInt32(&p.calls, 1)
	if p.block {
		<-ctx.Done()
		return
	}
	ready := make(chan struct{})
	go func() {
		for atomic.LoadInt32(&p.started) < int32(len(domains)) {
			runtime.Gosched()
		}
		close(ready)
	}()
	var wg sync.WaitGroup
	for i := range domains {
		wg.Add(1)
		go func() {
			defer wg.Done()
			atomic.AddInt32(&p.started, 1)
			<-ready
			check, ok := p.results[i]
			if !ok {
				check = DomainCheck{Domain: domains[i], Status: DomainStatusNetworkError}
			}
			each(i, check)
		}()
	}
	wg.Wait()
}

// A remembered pool member is used directly: no probe request at all, which is
// what keeps a normal command from paying for the pool.
func TestSelectDomainUsesARememberedDomainWithoutProbing(t *testing.T) {
	pool := []string{"https://a.example", "https://b.example", "https://c.example"}
	probe := &probeRecorder{}

	selection, err := SelectDomain(t.Context(), DomainSelectOptions{Pool: pool, Remembered: pool[1], Probe: probe.probe})
	if err != nil {
		t.Fatalf("SelectDomain() error = %v", err)
	}
	if selection.Domain != pool[1] || !selection.Remembered {
		t.Fatalf("SelectDomain() = %+v, want the remembered domain", selection)
	}
	if got := atomic.LoadInt32(&probe.calls); got != 0 {
		t.Fatalf("probed %d times, want 0 on a remembered hit", got)
	}
	if len(selection.Candidates) != len(pool) {
		t.Fatalf("Candidates = %+v, want one per pool member", selection.Candidates)
	}
	if selection.Candidates[1].Reason != DomainReasonRemembered {
		t.Errorf("chosen reason = %q, want %q", selection.Candidates[1].Reason, DomainReasonRemembered)
	}
}

// A remembered domain outside the pool is not a candidate: the pool is probed.
func TestSelectDomainProbesWhenTheRememberedDomainIsOutsideThePool(t *testing.T) {
	pool := []string{"https://a.example", "https://b.example"}
	probe := &probeRecorder{results: map[int]DomainCheck{
		1: {Domain: pool[1], Status: DomainStatusHealthy, ZLibEAPI: true},
	}}

	selection, err := SelectDomain(t.Context(), DomainSelectOptions{
		Pool: pool, Remembered: "https://outside.example", Probe: probe.probe,
	})
	if err != nil {
		t.Fatalf("SelectDomain() error = %v", err)
	}
	if selection.Domain != pool[1] || selection.Remembered {
		t.Fatalf("SelectDomain() = %+v, want the healthy pool member", selection)
	}
	if got := atomic.LoadInt32(&probe.calls); got != 1 {
		t.Fatalf("probed %d times, want 1", got)
	}
	if got := atomic.LoadInt32(&probe.started); got != int32(len(pool)) {
		t.Fatalf("started %d probes, want a concurrent probe of all %d candidates", got, len(pool))
	}
	if selection.Candidates[0].Reason != DomainReasonUnreachable {
		t.Errorf("rejected reason = %q, want %q", selection.Candidates[0].Reason, DomainReasonUnreachable)
	}
	if selection.Candidates[1].Reason != DomainReasonSelected {
		t.Errorf("chosen reason = %q, want %q", selection.Candidates[1].Reason, DomainReasonSelected)
	}
}

// The first usable answer in pool order wins even when a later candidate
// answers sooner, because the earlier one gets the grace window.
func TestSelectDomainWaitsForAnEarlierCandidateWithinTheGraceWindow(t *testing.T) {
	pool := []string{"https://a.example", "https://b.example"}
	delay := 40 * time.Millisecond
	probe := func(ctx context.Context, domains []string, each func(int, DomainCheck)) {
		var wg sync.WaitGroup
		wg.Add(len(domains))
		for i := range domains {
			go func() {
				defer wg.Done()
				check := DomainCheck{Domain: domains[i], Status: DomainStatusHealthy, ZLibEAPI: true}
				if i == 0 {
					time.Sleep(delay)
				}
				each(i, check)
			}()
		}
		wg.Wait()
	}

	selection, err := SelectDomain(t.Context(), DomainSelectOptions{
		Pool: pool, Probe: probe, Grace: 500 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("SelectDomain() error = %v", err)
	}
	if selection.Domain != pool[0] {
		t.Fatalf("SelectDomain() = %q, want the earlier candidate %q", selection.Domain, pool[0])
	}
	if selection.Candidates[1].Reason != DomainReasonReachable {
		t.Errorf("later reason = %q, want %q", selection.Candidates[1].Reason, DomainReasonReachable)
	}
}

// Nothing usable: the error carries one check per candidate and says the pool
// is exhausted, which is a fact about the whole pool and nothing less.
func TestSelectDomainReportsEveryCandidateWhenAllFail(t *testing.T) {
	pool := []string{"https://a.example", "https://b.example", "https://c.example"}
	probe := &probeRecorder{results: map[int]DomainCheck{
		0: {Domain: pool[0], Status: DomainStatusNetworkError},
		1: {Domain: pool[1], Status: DomainStatusChallenged},
		2: {Domain: pool[2], Status: DomainStatusHealthy},
	}}

	_, err := SelectDomain(t.Context(), DomainSelectOptions{Pool: pool, Probe: probe.probe})
	if !errors.Is(err, ErrDomainPoolExhausted) {
		t.Fatalf("SelectDomain() error = %v, want ErrDomainPoolExhausted", err)
	}
	var exhausted *DomainPoolExhaustedError
	if !errors.As(err, &exhausted) {
		t.Fatalf("error = %T, want a DomainPoolExhaustedError", err)
	}
	if len(exhausted.Checks) != len(pool) {
		t.Fatalf("Checks = %+v, want one per candidate", exhausted.Checks)
	}
	for i, check := range exhausted.Checks {
		if check.Domain != pool[i] {
			t.Errorf("Checks[%d].Domain = %q, want %q", i, check.Domain, pool[i])
		}
	}
	for _, want := range []string{"exhausted", pool[0], pool[1], pool[2], "zlib doctor"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not mention %q", err, want)
		}
	}
}

// A probe phase that never finishes still ends at the budget.
func TestSelectDomainEndsAtTheProbeBudget(t *testing.T) {
	pool := []string{"https://a.example", "https://b.example"}
	probe := &probeRecorder{block: true}

	start := time.Now()
	_, err := SelectDomain(t.Context(), DomainSelectOptions{Pool: pool, Probe: probe.probe, Budget: 60 * time.Millisecond})
	if !errors.Is(err, ErrDomainPoolExhausted) {
		t.Fatalf("SelectDomain() error = %v, want ErrDomainPoolExhausted", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("SelectDomain() took %v, want it bounded by the budget", elapsed)
	}
}

// An empty pool has no candidate to blame, so it is an exhausted pool with no
// checks rather than a panic or an empty choice.
func TestSelectDomainWithAnEmptyPool(t *testing.T) {
	selection, err := SelectDomain(t.Context(), DomainSelectOptions{})
	if !errors.Is(err, ErrDomainPoolExhausted) {
		t.Fatalf("SelectDomain() error = %v, want ErrDomainPoolExhausted", err)
	}
	if selection.Domain != "" {
		t.Fatalf("SelectDomain() chose %q from an empty pool", selection.Domain)
	}
}

// Only SelectDomain reports the pool as exhausted. A request that stopped at
// its attempt cap has not tried the rest of the pool, so claiming exhaustion
// would contradict what doctor reports.
func TestOnlyDomainSelectionReportsThePoolAsExhausted(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	// errors.go declares the sentinel; domain_select.go is the one producer.
	allowed := map[string]bool{"errors.go": true, "domain_select.go": true}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") || allowed[name] {
			continue
		}
		body, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(body), "ErrDomainPoolExhausted") {
			t.Errorf("%s reports ErrDomainPoolExhausted; only SelectDomain may", name)
		}
	}
}

// A remembered domain whose last download failed does not decide the run: the
// pool is probed, because the remembered answer is the one known to disappoint.
func TestSelectDomainProbesWhenTheRememberedDomainIsDemoted(t *testing.T) {
	pool := []string{"https://a.example", "https://b.example"}
	probe := &probeRecorder{results: map[int]DomainCheck{
		1: {Domain: pool[1], Status: DomainStatusHealthy, ZLibEAPI: true},
	}}

	selection, err := SelectDomain(t.Context(), DomainSelectOptions{
		Pool:       pool,
		Remembered: pool[0],
		Demotions:  map[string]time.Time{domainHost(pool[0]): time.Now()},
		Probe:      probe.probe,
	})
	if err != nil {
		t.Fatalf("SelectDomain() error = %v", err)
	}
	if selection.Remembered {
		t.Fatalf("SelectDomain() = %+v, want a probe instead of the remembered domain", selection)
	}
	if selection.Domain != pool[1] {
		t.Errorf("Domain = %q, want the healthy unmarked %q", selection.Domain, pool[1])
	}
	if got := atomic.LoadInt32(&probe.calls); got != 1 {
		t.Errorf("probed %d times, want 1", got)
	}
	if got := selection.Candidates[0].Reason; got != DomainReasonDemoted {
		t.Errorf("demoted reason = %q, want %q", got, DomainReasonDemoted)
	}
}

// A mark orders candidates; it never removes the only one. With a single
// demoted pool member the selection still answers with it.
func TestSelectDomainReturnsASingleDemotedCandidate(t *testing.T) {
	pool := []string{"https://only.example"}
	probe := &probeRecorder{results: map[int]DomainCheck{
		0: {Domain: pool[0], Status: DomainStatusHealthy, ZLibEAPI: true},
	}}

	selection, err := SelectDomain(t.Context(), DomainSelectOptions{
		Pool:      pool,
		Demotions: map[string]time.Time{domainHost(pool[0]): time.Now()},
		Probe:     probe.probe,
	})
	if err != nil {
		t.Fatalf("SelectDomain() error = %v", err)
	}
	if selection.Domain != pool[0] {
		t.Fatalf("Domain = %q, want the only candidate", selection.Domain)
	}
	if selection.Candidates[0].Reason != DomainReasonDemoted {
		t.Errorf("reason = %q, want %q", selection.Candidates[0].Reason, DomainReasonDemoted)
	}
}

// A probe prefers the first usable unmarked candidate in pool order. A demoted
// candidate that answers is chosen only when no unmarked candidate answered,
// and a mark never overrides a probe verdict: an unusable unmarked host still
// loses to a usable demoted one.
func TestSelectDomainPrefersAnUnmarkedAnswerOverADemotedOne(t *testing.T) {
	tests := []struct {
		name  string
		pool  []string
		marks []string
		want  int
	}{
		{
			name:  "unmarked healthy wins over a demoted healthy",
			pool:  []string{"https://demoted.example", "https://unmarked.example"},
			marks: []string{"https://demoted.example"},
			want:  1,
		},
		{
			name:  "demoted healthy beats an unusable unmarked host",
			pool:  []string{"https://demoted.example", "https://broken.example"},
			marks: []string{"https://demoted.example"},
			want:  0,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			results := map[int]DomainCheck{
				0: {Domain: test.pool[0], Status: DomainStatusHealthy, ZLibEAPI: true},
			}
			if test.want == 1 {
				results[1] = DomainCheck{Domain: test.pool[1], Status: DomainStatusHealthy, ZLibEAPI: true}
			} else {
				results[1] = DomainCheck{Domain: test.pool[1], Status: DomainStatusNetworkError}
			}
			demotions := map[string]time.Time{}
			for _, origin := range test.marks {
				demotions[domainHost(origin)] = time.Now()
			}
			probe := &probeRecorder{results: results}
			selection, err := SelectDomain(t.Context(), DomainSelectOptions{
				Pool:      test.pool,
				Demotions: demotions,
				Probe:     probe.probe,
				Grace:     time.Millisecond,
			})
			if err != nil {
				t.Fatalf("SelectDomain() error = %v", err)
			}
			if selection.Domain != test.pool[test.want] {
				t.Fatalf("Domain = %q, want %q", selection.Domain, test.pool[test.want])
			}
		})
	}
}
