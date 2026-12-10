package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"charm.land/lipgloss/v2"
	"github.com/heartleo/zlib/internal/config"
	"github.com/heartleo/zlib/internal/zlib"
	"github.com/spf13/cobra"
)

// domainPin names what fixed the domain for a run, so a failure can name the
// one action that releases it.
type domainPin string

const (
	pinNone domainPin = ""
	// pinEnv is a real environment variable: nothing the CLI can write changes
	// it, so the message says to unset it in the shell.
	pinEnv domainPin = "ZLIB_DOMAIN in the environment"
	// pinEnvFile is a ZLIB_DOMAIN assignment in an .env file. Choosing
	// Automatic on the settings domain page removes the config-dir line.
	pinEnvFile domainPin = "ZLIB_DOMAIN in an .env file"
	// pinSession is a saved login the user pointed at one domain.
	pinSession domainPin = "the saved login"
	// pinFlag is the --domain flag: a choice for this sign-in, which the
	// session then records as the saved login.
	pinFlag domainPin = "the --domain flag"
)

// domainChoice is what a run should do with the domain: which one to start on,
// what fixed it, and whether a failed request may move to another.
type domainChoice struct {
	Domain string
	Pin    domainPin
	// PinPath is the .env file holding the assignment, when one does.
	PinPath string
	// Remembered is true when a saved pool domain decides the start without a
	// probe.
	Remembered bool
	// Selected is true when this run picked the domain from the pool.
	Selected bool
	// Automatic is true when rotation may move the domain during the run.
	Automatic bool
}

// Pinned reports whether the domain came from user intent, which no automatic
// behaviour may override.
func (c domainChoice) Pinned() bool { return c.Pin != pinNone }

// describePin is the phrase a message uses to name the release action.
func (c domainChoice) describePin() string {
	switch c.Pin {
	case pinEnv:
		return "ZLIB_DOMAIN is set in the environment; unset it to let the pool choose"
	case pinEnvFile:
		if c.PinPath != "" {
			return "ZLIB_DOMAIN is set in " + c.PinPath + "; choose Automatic in `zlib config` to let the pool choose"
		}
		return "ZLIB_DOMAIN is set in an .env file; choose Automatic in `zlib config` to let the pool choose"
	case pinSession:
		return "the saved login is pinned to " + c.Domain + "; choose Automatic in `zlib config` to let the pool choose"
	case pinFlag:
		return "--domain pinned " + c.Domain + " for this sign-in; run `zlib login` without it to let the pool choose"
	}
	return ""
}

// resolveDomain decides the domain from the pins and the saved session without
// touching the network. An empty Domain means nothing decides it yet.
func resolveDomain(session config.Session) domainChoice {
	choice := domainChoice{Automatic: domainAutoEnabled()}

	// A trailing slash is the same origin: normalize it so a pin compares and
	// renders like every other domain.
	if domain := strings.TrimRight(strings.TrimSpace(os.Getenv(zlib.EnvDomain)), "/"); domain != "" {
		choice.Domain = domain
		choice.Pin, choice.PinPath = domainPinFor(domain)
		// A pinned domain is what the user asked for: a failed request must
		// report it, not quietly answer from another mirror.
		choice.Automatic = false
		return choice
	}

	domain := strings.TrimSpace(session.Domain)
	if domain == "" {
		return choice
	}
	if session.DomainSource == config.DomainSourceUser {
		choice.Domain = domain
		choice.Pin = pinSession
		choice.Automatic = false
		return choice
	}
	choice.Domain = domain
	choice.Remembered = true
	return choice
}

// domainPinFor names what holds the effective ZLIB_DOMAIN value. Precedence is
// the one godotenv applies: the real environment, then the working-directory
// .env, then the config-dir .env.
func domainPinFor(domain string) (domainPin, string) {
	if strings.TrimSpace(settingsEnvValue(zlib.EnvDomain)) != "" {
		return pinEnv, ""
	}
	for _, path := range dotEnvDomainPaths() {
		if value, ok := readDotEnvDomain(path); ok && value == domain {
			return pinEnvFile, path
		}
	}
	// Set by something the CLI cannot see, such as a shell profile it did not
	// load: treat it as the environment rather than invent a file.
	return pinEnv, ""
}

// settingsEnvValue is the value a name held before .env was loaded, so a
// variable from the user's shell is told apart from one an .env file set.
func settingsEnvValue(name string) string {
	return strings.TrimSpace(settingsEnvironment[name])
}

// dotEnvDomainPaths lists the .env files that can hold ZLIB_DOMAIN, in the
// order godotenv reads them.
func dotEnvDomainPaths() []string {
	paths := make([]string, 0, 2)
	if wd, err := os.Getwd(); err == nil {
		paths = append(paths, filepath.Join(wd, ".env"))
	}
	if path, err := globalDotEnvPath(); err == nil {
		paths = append(paths, path)
	}
	return paths
}

// domainAutoEnabled reports whether ZLIB_DOMAIN_AUTO leaves automatic selection
// on. It is on unless the value is one of the documented off words.
func domainAutoEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(zlib.EnvDomainAuto))) {
	case "0", "false", "off", "no":
		return false
	}
	return true
}

// loginDomainChoice describes what fixed a login domain, so a failure names the
// release action instead of telling the user to set ZLIB_DOMAIN.
func loginDomainChoice(domain, source string) domainChoice {
	choice := domainChoice{Domain: domain, Automatic: domainAutoEnabled()}
	if source != config.DomainSourceUser {
		return choice
	}
	choice.Automatic = false
	// An environment or .env value is what pinned it; otherwise the flag did,
	// unless this run is logging back into the pin a session already records.
	if strings.TrimSpace(os.Getenv(zlib.EnvDomain)) != "" {
		choice.Pin, choice.PinPath = domainPinFor(domain)
		return choice
	}
	if session, err := config.LoadSession(); err == nil && strings.TrimSpace(session.Domain) == domain {
		choice.Pin = pinSession
		return choice
	}
	choice.Pin = pinFlag
	return choice
}

// enableDomainRotation gives a signing-in client the pool when the pool chose
// the domain, so a mirror that stops answering mid-sign-in moves to the next
// candidate instead of failing the login. A pinned domain keeps its one origin.
func enableDomainRotation(c *zlib.Client, source string) {
	if source != config.DomainSourcePool || !domainAutoEnabled() {
		return
	}
	c.SetDomainPool(domainPool())
	c.SetAutomaticDomain(true)
}

// resolveRunDomain picks the domain a command runs on, probing the pool only
// when no pin and nothing remembered decides it.
func resolveRunDomain(ctx context.Context, session config.Session) (domainChoice, error) {
	choice := resolveDomain(session)
	if choice.Domain != "" {
		return choice, nil
	}
	if !choice.Automatic {
		return choice, fmt.Errorf("%w: nothing is saved and %s turns automatic selection off", zlib.ErrNoDomain, zlib.EnvDomainAuto)
	}
	selection, err := zlib.SelectDomain(ctx, zlib.DomainSelectOptions{Pool: domainPool()})
	if err != nil {
		return choice, err
	}
	choice.Domain = selection.Domain
	choice.Selected = true
	return choice, nil
}

// markSessionPoolChosen turns a pinned saved login into a pool one, so the next
// run may pick another mirror. It never creates a session.
func markSessionPoolChosen() error {
	session, err := config.LoadSession()
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if session.DomainSource == config.DomainSourcePool {
		return nil
	}
	session.DomainSource = config.DomainSourcePool
	return saveSessionForDomain(session)
}

// domainRun remembers what a command chose, so the run can save the domain it
// ended on exactly once.
type domainRun struct {
	client  *zlib.Client
	session config.Session
	choice  domainChoice
}

// parseAllowedDomain validates a domain the user named. It is a variable so a
// test can accept a local origin instead of a real mirror.
var parseAllowedDomain = zlib.ParseAllowedDomain

// saveSessionForDomain is a variable so a test can count the writes.
var saveSessionForDomain = config.SaveSession

var (
	domainRunMu sync.Mutex
	currentRun  *domainRun
)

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

// activePin is the pin of the run in progress, if it had one. A failure on a
// pinned domain has to name the pin, because the pool could not have fixed it.
func activePin() (domainChoice, bool) {
	domainRunMu.Lock()
	defer domainRunMu.Unlock()
	if currentRun == nil || !currentRun.choice.Pinned() {
		return domainChoice{}, false
	}
	return currentRun.choice, true
}

// beginDomainRun records the client and choice a command just made.
func beginDomainRun(client *zlib.Client, session config.Session, choice domainChoice) {
	domainRunMu.Lock()
	defer domainRunMu.Unlock()
	currentRun = &domainRun{client: client, session: session, choice: choice}
}

// settleDomainRun saves the domain the run ended on, unless a pin decided it.
// A rotation that found a better mirror is worth remembering only when the pool
// chose; a pinned domain stays where the user put it, and a working-directory
// .env stays byte-identical.
func settleDomainRun() error {
	domainRunMu.Lock()
	run := currentRun
	currentRun = nil
	domainRunMu.Unlock()
	if run == nil || run.client == nil || run.choice.Pinned() {
		return nil
	}
	final := run.client.Domain()
	if final == "" {
		return nil
	}

	session, err := config.LoadSession()
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	// Another command may have pinned the session while this one ran.
	if session.DomainSource == config.DomainSourceUser {
		return nil
	}
	if session.Domain == final && session.DomainSource == config.DomainSourcePool {
		return nil
	}
	session.Domain = final
	session.DomainSource = config.DomainSourcePool
	if err := saveSessionForDomain(session); err != nil {
		return fmt.Errorf("could not remember the domain: %w", err)
	}
	return nil
}
