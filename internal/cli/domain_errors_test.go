package cli

import (
	"errors"
	"net"
	"net/url"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/heartleo/zlib/internal/config"
	zlib "github.com/heartleo/zlib/internal/zlib"
)

// A selection that found nothing says the pool is exhausted, because it tried
// every candidate it has.
func TestPoolExhaustionTextSaysThePoolIsExhausted(t *testing.T) {
	err := &zlib.DomainPoolExhaustedError{Checks: []zlib.DomainCheck{
		{Domain: "https://z-lib.gd", Status: zlib.DomainStatusNetworkError},
		{Domain: "https://zlib.bz", Status: zlib.DomainStatusChallenged},
	}}
	text := ansi.Strip(formatCLIError(err))
	if !strings.Contains(text, "no domain in the pool answered") {
		t.Fatalf("exhaustion text = %q", text)
	}
	if !strings.Contains(text, "z-lib.gd: unreachable") || !strings.Contains(text, "zlib.bz: challenge") {
		t.Fatalf("exhaustion text does not list the probe results: %q", text)
	}
	if !strings.Contains(text, "zlib doctor") {
		t.Fatalf("exhaustion text does not point at doctor: %q", text)
	}
}

// A rotation that stopped early never claims exhaustion, and it hides the
// failure that ended the loop rather than printing the anti-bot text.
func TestStoppedRotationTextNamesTheCountsOnly(t *testing.T) {
	err := &zlib.DomainRotationStoppedError{
		Tried:   3,
		Total:   14,
		Untried: []string{"z-lib.by", "zlib.bz"},
		Cause:   &zlib.BotProtectionError{StatusCode: 513, URL: "https://z-lib.fm/eapi"},
	}
	if !errors.Is(err, zlib.ErrDomainRotationStopped) {
		t.Fatal("the test error is not a stopped rotation")
	}
	text := ansi.Strip(formatCLIError(err))
	if !strings.Contains(text, "tried 3 of 14") || !strings.Contains(text, "z-lib.by") || !strings.Contains(text, "zlib.bz") {
		t.Fatalf("stopped rotation text lost the counts: %q", text)
	}
	if strings.Contains(strings.ToLower(text), "exhausted") {
		t.Fatalf("stopped rotation claims exhaustion: %q", text)
	}
	if strings.Contains(text, "DiamWall") {
		t.Fatalf("stopped rotation printed the anti-bot text instead: %q", text)
	}
}

// A failure on a pinned domain names the pin and its release action, and never
// suggests a mirror the user did not choose.
func TestPinnedFailureNamesThePin(t *testing.T) {
	choice := domainChoice{Domain: "https://z-lib.gd", Pin: pinEnv, Automatic: false}
	beginDomainRun(nil, config.Session{}, choice)
	t.Cleanup(func() { _ = settleDomainRun() })

	cases := map[string]error{
		"network":  &url.Error{Op: "Get", URL: "https://z-lib.gd/eapi/book/search", Err: &net.OpError{Op: "dial", Err: errors.New("connection refused")}},
		"anti-bot": &zlib.BotProtectionError{StatusCode: 513, URL: "https://z-lib.gd/eapi/book/search"},
	}
	for name, err := range cases {
		text := ansi.Strip(formatCLIError(err))
		if !strings.Contains(text, zlib.EnvDomain) || !strings.Contains(text, "unset it to let the pool choose") {
			t.Fatalf("%s pin text = %q", name, text)
		}
		if strings.Contains(text, "find a reachable domain") || strings.Contains(text, "set "+zlib.EnvDomain) {
			t.Fatalf("%s failure suggests another domain: %q", name, text)
		}
	}
}

// A host outside the pool keeps the generic message, even while a pinned run is
// in progress: the pin says nothing about a CDN or GitHub.
func TestUnrelatedHostKeepsTheGenericText(t *testing.T) {
	beginDomainRun(nil, config.Session{}, domainChoice{Domain: "https://z-lib.gd", Pin: pinEnv, Automatic: false})
	t.Cleanup(func() { _ = settleDomainRun() })

	err := &url.Error{Op: "Get", URL: "https://cdn.example.com/books/a.epub", Err: errors.New("connection refused")}
	text := ansi.Strip(formatCLIError(err))
	if !strings.Contains(text, "Please check your connection and try again.") || strings.Contains(text, zlib.EnvDomain) {
		t.Fatalf("unrelated host text = %q", text)
	}
}
