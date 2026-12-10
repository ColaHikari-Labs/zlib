package cli

import (
	"context"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/heartleo/zlib/internal/config"
	"github.com/heartleo/zlib/internal/zlib"
	"github.com/spf13/cobra"
)

// runDomain is the domain a command starts on and where it came from.
type runDomain struct {
	// Domain is the origin the run starts on, empty when nothing is known yet.
	Domain string
	// Remembered is true when the saved session domain decides the start
	// without a probe.
	Remembered bool
	// Selected is true when this run probed the pool and picked the domain.
	Selected bool
	// Checks are the probe results the selection saw, so rotation can prefer
	// the candidates that answered.
	Checks []zlib.DomainCheck
	// Retired is a saved domain the pool no longer offers, such as a removed
	// mirror. It decides nothing; the reports name it so the change is visible.
	Retired string
}

// modeText names how the domain was decided, for the doctor report. There is
// only one mode — the pool decides — and what differs is whether the saved
// domain won or a probe did.
func (d runDomain) modeText() string {
	switch {
	case d.Selected:
		return "automatic (pool), first healthy answer"
	case d.Remembered:
		return "automatic (pool), remembered"
	}
	return "automatic (pool)"
}

// startDomain is the domain a run starts from without touching the network:
// the one the last run ended on, while the pool still offers it. Automatic
// selection owns every other decision, so there is nothing else to consult.
func startDomain(session config.Session) runDomain {
	domain := strings.TrimRight(strings.TrimSpace(session.Domain), "/")
	if domain == "" {
		return runDomain{}
	}
	for _, candidate := range domainPool() {
		if strings.TrimRight(strings.TrimSpace(candidate), "/") == domain {
			return runDomain{Domain: domain, Remembered: true}
		}
	}
	// The pool no longer offers the saved domain — a removed mirror, or one
	// saved by an older version. SelectDomain would reject it too, so the run
	// starts from a probe and the reports name the change.
	return runDomain{Retired: domain}
}

// domainPool is the candidate list every run and the reports use. It is a
// variable so a test can name local origins instead of real mirrors.
var domainPool = zlib.KnownDomains

// domainFailures is the saved demotion marks: a mirror that failed a download,
// with when it failed. An unreadable config is no marks, because losing the
// hints must not stop a command.
func domainFailures() map[string]time.Time {
	cfg, err := config.LoadConfig()
	if err != nil || len(cfg.DomainFailures) == 0 {
		return nil
	}
	return cfg.DomainFailures
}

// recordDomainFailure is the hook a client calls when a download fails or
// succeeds: at zero clears the mark, otherwise it records one. A write failure
// is dropped: a demotion is a hint for later runs, never a reason to fail the
// download that just happened.
func recordDomainFailure(host string, at time.Time) {
	host = strings.TrimSpace(host)
	if host == "" {
		return
	}
	_ = config.UpdateConfig(func(c *config.Config) {
		if at.IsZero() {
			c.ClearDomainFailure(host)
			return
		}
		c.MarkDomainFailure(host, at)
	})
}

// resolveRunDomain picks the domain a command runs on. The saved domain wins
// without a probe while it is not demoted; otherwise the pool is probed.
func resolveRunDomain(ctx context.Context, session config.Session) (runDomain, error) {
	start := startDomain(session)
	selection, err := zlib.SelectDomain(ctx, zlib.DomainSelectOptions{
		Pool:       domainPool(),
		Remembered: start.Domain,
		Demotions:  domainFailures(),
	})
	if err != nil {
		return start, err
	}
	start.Domain = selection.Domain
	start.Remembered = selection.Remembered
	start.Selected = !selection.Remembered
	start.Checks = selection.Checks
	return start, nil
}

// domainRun remembers what a command chose, so the run can save the domain it
// answered on exactly once.
type domainRun struct {
	client  *zlib.Client
	session config.Session
	choice  runDomain
	// account is the saved account the client served, empty for the session
	// client. A download run started from an account pool settles into that
	// account's own Domain instead of the top-level one.
	account string
	// seq is the order the run began, so the exit drain settles the oldest
	// first and the last command's answer is the one left saved.
	seq uint64
}

// parseAllowedDomain validates a domain the user named, through a mirror entry
// or a redirect target. It is a variable so a test can accept a local origin.
var parseAllowedDomain = zlib.ParseAllowedDomain

// applyDomainPool gives a client the pool, the recorded marks and the hook that
// writes them. Every client that serves a command needs all three, so a download
// that fails after login rotates to another candidate and is remembered exactly
// as it is for the session client.
func applyDomainPool(c *zlib.Client) {
	c.SetDomainPool(domainPool())
	c.SetDomainDemotions(domainFailures())
	c.SetDomainFailureHook(recordDomainFailure)
}

// saveSessionForDomain is a variable so a test can count the writes.
var saveSessionForDomain = config.SaveSession

var (
	domainRunsMu sync.Mutex
	// domainSettleMu serialises the load, change and save of a settle. Two
	// server requests ending together would otherwise read the same session and
	// the later write would drop the earlier one's domain.
	domainSettleMu sync.Mutex
	// pendingRuns holds one run per client, keyed by the client that made it.
	// Keying by client is what lets a request settle exactly its own rotation
	// while another request is still running.
	pendingRuns = map[*zlib.Client]*domainRun{}
	// domainRunSeq numbers the runs in the order they began.
	domainRunSeq uint64
)

// domainRuns is the set of clients one command, tool call or server request
// started. Settling it takes only those runs, so two concurrent requests can
// neither lose a write nor credit one with the other's domain.
type domainRuns struct {
	mu      sync.Mutex
	clients []*zlib.Client
}

type domainRunsKey struct{}

// withDomainScope gives ctx a place to collect the clients it starts.
func withDomainScope(ctx context.Context) (context.Context, *domainRuns) {
	scope := &domainRuns{}
	return context.WithValue(ctx, domainRunsKey{}, scope), scope
}

// trackDomainRun adds a client to the scope ctx carries, so the request that
// built it settles it and no other request does.
func trackDomainRun(ctx context.Context, client *zlib.Client) {
	scope, ok := ctx.Value(domainRunsKey{}).(*domainRuns)
	if !ok || scope == nil || client == nil {
		return
	}
	scope.mu.Lock()
	defer scope.mu.Unlock()
	scope.clients = append(scope.clients, client)
}

// settle saves every run the scope collected and forgets them, so a later
// request cannot settle a finished one.
func (s *domainRuns) settle() error {
	s.mu.Lock()
	clients := s.clients
	s.clients = nil
	s.mu.Unlock()
	var first error
	for _, client := range clients {
		if err := settleClientDomain(client); err != nil && first == nil {
			first = err
		}
	}
	return first
}

func init() {
	// After the command finishes, remember the domain the run ended on. A
	// failure to write it is worth a warning, never a failed command: the
	// request itself already succeeded.
	rootCmd.PersistentPostRun = func(cmd *cobra.Command, args []string) {
		if err := settleDomainRun(); err != nil {
			lipgloss.Fprintln(cmd.ErrOrStderr(), colorFaint(symbolInfo)+" "+safeText(err.Error()))
		}
	}
}

// beginDomainRun records the client and choice a command just made.
func beginDomainRun(client *zlib.Client, session config.Session, choice runDomain) {
	domainRunsMu.Lock()
	defer domainRunsMu.Unlock()
	domainRunSeq++
	pendingRuns[client] = &domainRun{client: client, session: session, choice: choice, seq: domainRunSeq}
}

// beginAccountDomainRun records the client that served an account download.
// The domain that answered for it belongs to that saved account, which is what
// the next run's account pool reads.
func beginAccountDomainRun(client *zlib.Client, account config.Account) {
	domainRunsMu.Lock()
	defer domainRunsMu.Unlock()
	domainRunSeq++
	pendingRuns[client] = &domainRun{client: client, account: accountKey(account), seq: domainRunSeq}
}

// settleClientDomain saves the domain one client answered on and takes its
// run, so exactly the request that owns that client writes it.
func settleClientDomain(client *zlib.Client) error {
	domainRunsMu.Lock()
	run := pendingRuns[client]
	delete(pendingRuns, client)
	domainRunsMu.Unlock()
	if run == nil {
		return nil
	}
	return run.settle()
}

// settleDomainRun settles every run still pending, which is what a CLI command
// does when it ends. A server request settles its own scope instead. Runs
// settle in the order they began, so a later command's answer wins over an
// earlier one's and the drain no longer depends on map order.
func settleDomainRun() error {
	domainRunsMu.Lock()
	runs := make([]*domainRun, 0, len(pendingRuns))
	for client, run := range pendingRuns {
		runs = append(runs, run)
		delete(pendingRuns, client)
	}
	domainRunsMu.Unlock()
	sort.Slice(runs, func(i, j int) bool { return runs[i].seq < runs[j].seq })
	var first error
	for _, run := range runs {
		if err := run.settle(); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// settle saves the domain the run answered on, so the next run starts there
// instead of probing. A run that only failed has no answer to save: writing
// the client's current domain would remember a candidate that never served it.
func (run *domainRun) settle() error {
	if run == nil || run.client == nil {
		return nil
	}
	final := run.client.AnsweredDomain()
	if final == "" {
		return nil
	}

	domainSettleMu.Lock()
	defer domainSettleMu.Unlock()

	session, err := config.LoadSession()
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if run.account != "" {
		return settleAccountDomain(session, run.account, final)
	}
	if session.Domain == final {
		return nil
	}
	session.Domain = final
	return saveSessionForDomain(session)
}

// settleAccountDomain writes the domain an account download ended on into that
// account, and into the top-level fields when it is the active account. A run
// that stayed on the account's domain writes nothing.
func settleAccountDomain(session config.Session, key, final string) error {
	if key == "" {
		return nil
	}
	if active := session.ActiveAccount(); accountKey(active) == key {
		if active.Domain == final {
			return nil
		}
		session.Domain = final
		return saveSessionForDomain(session)
	}
	for i, account := range session.Accounts {
		if accountKey(account) != key {
			continue
		}
		if account.Domain == final {
			return nil
		}
		session.Accounts[i].Domain = final
		return saveSessionForDomain(session)
	}
	// The account disappeared while the download ran; its domain has nowhere
	// to go and the download itself succeeded.
	return nil
}
