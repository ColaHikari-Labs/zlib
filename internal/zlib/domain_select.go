package zlib

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
)

// domainSelectGrace is how long a faster later candidate waits for an earlier
// one to answer before it wins. Without it a mirror that happens to reply first
// would beat a built-in domain for no reason, and the remembered choice would
// drift on every run.
const domainSelectGrace = 250 * time.Millisecond

// DomainReason is why a pool member was or was not chosen.
type DomainReason string

const (
	// DomainReasonSelected marks the candidate the selection chose.
	DomainReasonSelected DomainReason = "selected"
	// DomainReasonRemembered marks the remembered domain used without a probe.
	DomainReasonRemembered DomainReason = "remembered, not probed"
	// DomainReasonReachable marks a candidate that answered but was not first.
	DomainReasonReachable DomainReason = "reachable, not first"
	// DomainReasonUnreachable marks a candidate that never answered.
	DomainReasonUnreachable DomainReason = "unreachable"
	// DomainReasonChallenge marks a candidate that served an HTML challenge.
	DomainReasonChallenge DomainReason = "challenge"
	// DomainReasonAntiBot marks a candidate blocked by anti-bot protection.
	DomainReasonAntiBot DomainReason = "anti-bot"
	// DomainReasonNotZLibEAPI marks a host that answered without being Z-Library.
	DomainReasonNotZLibEAPI DomainReason = "not the Z-Library EAPI"
	// DomainReasonNotProbed marks a candidate whose probe was cancelled.
	DomainReasonNotProbed DomainReason = "not probed"
	// DomainReasonDemoted marks a candidate whose last download failed. It is
	// still a candidate: the mark orders the pool, it does not remove anyone.
	DomainReasonDemoted DomainReason = "demoted after a failed download"
)

// domainDemotionTTL is how long a failed download keeps a mirror demoted. It is
// the same span internal/config stores a mark for.
const domainDemotionTTL = 24 * time.Hour

// DomainCandidate is one pool member and the reason it was or was not chosen.
type DomainCandidate struct {
	Domain string       `json:"domain"`
	Reason DomainReason `json:"reason"`
}

// DomainSelection is the outcome of choosing a domain from the pool.
type DomainSelection struct {
	// Domain is the chosen origin, empty when nothing in the pool was usable.
	Domain string
	// Remembered is true when the saved domain won without a probe.
	Remembered bool
	// Candidates carries every pool member in pool order with its reason.
	Candidates []DomainCandidate
	// Checks carries one check per pool member, in pool order. A cancelled
	// probe leaves a zero check for that member.
	Checks []DomainCheck
}

// DomainProbeFunc reports each candidate's check as it finishes.
type DomainProbeFunc func(ctx context.Context, domains []string, each func(index int, check DomainCheck))

// DomainSelectOptions configures SelectDomain. Zero values are the defaults.
type DomainSelectOptions struct {
	// Pool is the only source of candidates, normally KnownDomains().
	Pool []string
	// Remembered is the saved domain. It wins when it is a pool member.
	Remembered string
	// Probe defaults to probing every candidate's EAPI info endpoint.
	Probe DomainProbeFunc
	// Budget bounds the whole probe phase. Defaults to domainProbeTimeout.
	Budget time.Duration
	// Grace is how long a later answer waits for an earlier candidate.
	Grace time.Duration
	// Demotions marks mirrors whose last download failed, by host. A marked
	// remembered domain is not trusted without a probe.
	Demotions map[string]time.Time
}

// SelectDomain chooses the domain a run should start on. A remembered pool
// member wins with no probe; otherwise the pool is probed concurrently and the
// first usable unmarked answer in pool order wins, after a short grace window
// for the candidates ahead of it. A demoted answer is chosen only when no
// unmarked candidate answered. When nothing is usable it returns an error
// wrapping ErrDomainPoolExhausted with one check per candidate.
func SelectDomain(ctx context.Context, opts DomainSelectOptions) (DomainSelection, error) {
	pool := normalizeDomainPool(opts.Pool)
	selection := DomainSelection{Checks: make([]DomainCheck, len(pool))}
	for i, domain := range pool {
		selection.Checks[i] = DomainCheck{Domain: domain}
	}
	if len(pool) == 0 {
		return selection, &DomainPoolExhaustedError{}
	}

	// A remembered domain wins without a probe only while no failed download
	// speaks against it: the one thing a remember can be wrong about is a
	// mirror that stopped working since it was saved.
	if remembered := normalizeDomain(opts.Remembered); slices.Contains(pool, remembered) && !domainDemoted(opts.Demotions, remembered) {
		selection.Domain = remembered
		selection.Remembered = true
		selection.Candidates = candidatesFor(pool, nil, slices.Index(pool, remembered), false, opts.Demotions)
		return selection, nil
	}

	probe := opts.Probe
	if probe == nil {
		probe = probeDomainCandidates
	}
	budget := opts.Budget
	if budget <= 0 {
		budget = domainProbeTimeout
	}
	grace := opts.Grace
	if grace <= 0 {
		grace = domainSelectGrace
	}

	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()

	// The channel is buffered for the whole pool, so a probe that finishes
	// after the selection was decided never blocks its goroutine.
	events := make(chan domainProbeEvent, len(pool))
	probeDone := make(chan struct{})
	go func() {
		defer close(probeDone)
		probe(ctx, pool, func(index int, check DomainCheck) {
			if index >= 0 && index < len(pool) {
				events <- domainProbeEvent{index: index, check: check}
			}
		})
	}()

	checks := make(map[int]DomainCheck, len(pool))
	// best is the answer the selection prefers: the first usable unmarked
	// candidate in pool order, or — only while no unmarked candidate answered —
	// the first usable demoted one.
	best := -1
	bestDemoted := false
	var graceUntil time.Time
	for {
		wait, decided := decideDomain(pool, checks, best, bestDemoted, graceUntil)
		if decided {
			break
		}
		var timer *time.Timer
		var timerC <-chan time.Time
		if wait >= 0 {
			if wait == 0 {
				break
			}
			timer = time.NewTimer(wait)
			timerC = timer.C
		}
		select {
		case event := <-events:
			if _, seen := checks[event.index]; seen {
				continue
			}
			checks[event.index] = event.check
			if DomainCheckUsable(event.check) {
				demoted := domainDemoted(opts.Demotions, pool[event.index])
				switch {
				case best < 0:
					best, bestDemoted = event.index, demoted
				case bestDemoted && !demoted:
					// An unmarked answer outranks every demoted one.
					best, bestDemoted = event.index, false
				case bestDemoted == demoted && event.index < best:
					best = event.index
				}
				if graceUntil.IsZero() {
					graceUntil = time.Now().Add(grace)
				}
			}
		case <-ctx.Done():
			if timer != nil {
				timer.Stop()
			}
			return domainSelectionResult(selection, pool, checks, opts.Demotions, -1, ctx.Err())
		case <-timerC:
		}
		if timer != nil {
			timer.Stop()
		}
	}
	// Stop the probes still in flight; their results are no longer needed.
	cancel()

	if best < 0 {
		return domainSelectionResult(selection, pool, checks, opts.Demotions, -1, nil)
	}
	return domainSelectionResult(selection, pool, checks, opts.Demotions, best, nil)
}

type domainProbeEvent struct {
	index int
	check DomainCheck
}

// decideDomain reports whether the selection can be made and, when it cannot
// yet, how long to wait for the candidates ahead of the best usable answer.
// Undecided with a negative wait means "wait for the next result".
func decideDomain(pool []string, checks map[int]DomainCheck, best int, bestDemoted bool, graceUntil time.Time) (time.Duration, bool) {
	if best < 0 {
		return -1, len(checks) == len(pool)
	}
	if bestDemoted {
		// A demoted answer is the answer only when no unmarked candidate
		// answers, so it waits for the rest of the pool, bounded by the probe
		// budget and the grace window.
		if len(checks) == len(pool) {
			return 0, true
		}
		return waitForGrace(graceUntil)
	}
	for i := range best {
		if _, answered := checks[i]; !answered {
			return waitForGrace(graceUntil)
		}
	}
	return 0, true
}

// waitForGrace keeps a candidate from deciding while a window for the ones
// ahead of it is still open. A closed window decides.
func waitForGrace(graceUntil time.Time) (time.Duration, bool) {
	if graceUntil.IsZero() {
		return -1, false
	}
	if remaining := time.Until(graceUntil); remaining > 0 {
		return remaining, false
	}
	return 0, true
}

// domainSelectionResult fills in the chosen domain and the per-candidate
// reasons. chosen is a pool index, or negative when nothing was usable.
func domainSelectionResult(selection DomainSelection, pool []string, checks map[int]DomainCheck, demotions map[string]time.Time, chosen int, cause error) (DomainSelection, error) {
	for index := range pool {
		check, probed := checks[index]
		if probed {
			selection.Checks[index] = check
		}
	}
	selection.Candidates = candidatesFor(pool, checks, chosen, true, demotions)

	if chosen >= 0 {
		selection.Domain = pool[chosen]
		return selection, nil
	}
	err := &DomainPoolExhaustedError{Checks: slices.Clone(selection.Checks)}
	if cause != nil {
		err.Cause = cause
	}
	return selection, err
}

// candidatesFor builds the per-candidate reasons. A negative chosen means no
// candidate was selected.
func candidatesFor(pool []string, checks map[int]DomainCheck, chosen int, probed bool, demotions map[string]time.Time) []DomainCandidate {
	candidates := make([]DomainCandidate, 0, len(pool))
	for index, domain := range pool {
		reason := DomainReasonNotProbed
		if domainDemoted(demotions, domain) {
			// A failed download is why the pool moved past it, whatever the
			// probe says: that is the reason a person can act on.
			reason = DomainReasonDemoted
		} else if index == chosen {
			reason = DomainReasonSelected
			if !probed {
				reason = DomainReasonRemembered
			}
		} else if checks != nil {
			if check, ok := checks[index]; ok {
				reason = DomainReasonForCheck(check)
			}
		}
		candidates = append(candidates, DomainCandidate{Domain: domain, Reason: reason})
	}
	return candidates
}

// DomainCheckUsable reports whether a probe result can carry EAPI requests: the
// host answered, and it answered as the Z-Library EAPI rather than with any
// other JSON. Selection, rotation and every report ask this one question, so a
// domain doctor calls usable is one a run will use.
func DomainCheckUsable(check DomainCheck) bool {
	return check.Status == DomainStatusHealthy && check.ZLibEAPI
}

// DomainReasonForCheck names a probe result for a report, so the CLI and the
// doctor page describe a candidate with the same words the selection uses.
func DomainReasonForCheck(check DomainCheck) DomainReason {
	switch check.Status {
	case DomainStatusHealthy:
		if check.ZLibEAPI {
			return DomainReasonReachable
		}
		return DomainReasonNotZLibEAPI
	case DomainStatusChallenged:
		return DomainReasonChallenge
	case DomainStatusDiamWallBlocked:
		return DomainReasonAntiBot
	case DomainStatusHTTPError:
		if check.HTTPStatus > 0 {
			return DomainReason(fmt.Sprintf("HTTP %d", check.HTTPStatus))
		}
		return DomainReasonNotZLibEAPI
	case DomainStatusInvalidDomain, DomainStatusNetworkError, DomainStatusRedirectLoop:
		return DomainReasonUnreachable
	}
	return DomainReasonUnreachable
}

// probeDomainCandidates is the default probe: the unauthenticated endpoint that
// proves a host speaks the EAPI.
func probeDomainCandidates(ctx context.Context, domains []string, each func(index int, check DomainCheck)) {
	ProbeDomainsEach(ctx, domains, DomainProbeOptions{Path: eapiDomainsInfoPath}, each)
}

// rankDomainCandidates orders the pool for one run's attempts. A mirror whose
// last download failed ranks below every unmarked candidate of the same kind,
// and a candidate that failed in this run ranks last of all. Only the first
// domainRotateDomains entries are ever tried. Every returned origin is a member
// of pool.
func rankDomainCandidates(pool []string, current string, checks map[string]DomainCheck, failed map[string]bool, demotions map[string]time.Time) []string {
	normalized := normalizeDomainPool(pool)
	current = normalizeDomain(current)

	rank := func(domain string) int {
		switch {
		case failed[domain]:
			return 8
		case domain == current && domainDemoted(demotions, domain):
			return 3
		case domain == current:
			return 0
		case domainDemoted(demotions, domain):
			if check, ok := checks[domain]; ok {
				if DomainCheckUsable(check) {
					return 4
				}
				return 7
			}
			return 5
		}
		if check, ok := checks[domain]; ok {
			if DomainCheckUsable(check) {
				return 1
			}
			return 6
		}
		return 2
	}

	type entry struct {
		domain string
		rank   int
	}
	entries := make([]entry, 0, len(normalized))
	for _, domain := range normalized {
		entries = append(entries, entry{domain: domain, rank: rank(domain)})
	}
	slices.SortStableFunc(entries, func(a, b entry) int { return a.rank - b.rank })

	ranked := make([]string, 0, len(entries))
	for _, e := range entries {
		ranked = append(ranked, e.domain)
	}
	return ranked
}

// normalizeDomainPool normalizes origins, drops empty entries, and removes
// duplicates while keeping pool order.
func normalizeDomainPool(pool []string) []string {
	normalized := make([]string, 0, len(pool))
	for _, domain := range pool {
		domain = normalizeDomain(domain)
		if domain == "" || slices.Contains(normalized, domain) {
			continue
		}
		normalized = append(normalized, domain)
	}
	return normalized
}

// poolMemberHosts returns the hosts of pool, for reporting a failure.
func poolMemberHosts(pool []string) []string {
	hosts := make([]string, 0, len(pool))
	for _, domain := range normalizeDomainPool(pool) {
		hosts = append(hosts, strings.TrimPrefix(domain, "https://"))
	}
	return hosts
}

// DomainDemoted reports whether a failed download still marks this origin, for
// the reports that explain a candidate. A mark older than domainDemotionTTL
// has expired and orders nothing.
func DomainDemoted(marks map[string]time.Time, origin string) bool {
	return domainDemoted(marks, origin)
}

// domainDemoted reports whether a failed download still marks this origin.
func domainDemoted(marks map[string]time.Time, origin string) bool {
	if len(marks) == 0 {
		return false
	}
	at, ok := marks[domainHost(origin)]
	if !ok {
		return false
	}
	return time.Since(at) <= domainDemotionTTL
}

// domainHost is origin at the level a person reads it: no scheme, no slash.
func domainHost(origin string) string {
	return strings.TrimPrefix(strings.TrimSuffix(normalizeDomain(origin), "/"), "https://")
}
