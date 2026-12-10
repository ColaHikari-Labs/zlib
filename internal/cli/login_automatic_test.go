package cli

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/heartleo/zlib/internal/config"
	zlib "github.com/heartleo/zlib/internal/zlib"
)

// With ZLIB_DOMAIN_AUTO=0 login must behave like every other command: use what
// is saved and probe nothing. The pool here cannot answer, so a probe would
// fail the test instead of passing it silently.
func TestLoginWithAutomaticOffUsesTheSavedDomain(t *testing.T) {
	noLoginDomain(t)
	server := eapiLoginServer(t)
	useTestPool(t, "http://127.0.0.1:1")
	if err := config.SaveSession(config.Session{Domain: server.URL, DomainSource: config.DomainSourcePool}); err != nil {
		t.Fatal(err)
	}
	t.Setenv(zlib.EnvDomainAuto, "0")

	var out bytes.Buffer
	account, accepted, err := loginAccount(context.Background(), loginOptions{
		Email:    "reader@example.com",
		Password: "secret",
		Out:      &out,
		Err:      &out,
	})
	if err != nil {
		t.Fatalf("loginAccount() error = %v", err)
	}
	if !accepted {
		t.Fatal("loginAccount() reported the user backed out")
	}
	if account.Domain != server.URL {
		t.Errorf("account domain = %q, want the saved %q", account.Domain, server.URL)
	}
	if account.DomainSource != config.DomainSourcePool {
		t.Errorf("account source = %q, want %q", account.DomainSource, config.DomainSourcePool)
	}
}

// With automatic selection off and nothing saved there is no domain to use, and
// the error says which switch turned it off.
func TestLoginWithAutomaticOffAndNothingSaved(t *testing.T) {
	noLoginDomain(t)
	var hits int
	pool := countingServer(t, &hits)
	useTestPool(t, pool.URL)
	t.Setenv(zlib.EnvDomainAuto, "0")

	var out bytes.Buffer
	_, _, err := loginAccount(context.Background(), loginOptions{
		Email:    "reader@example.com",
		Password: "secret",
		Out:      &out,
		Err:      &out,
	})
	if !errors.Is(err, zlib.ErrNoDomain) {
		t.Fatalf("loginAccount() error = %v, want ErrNoDomain", err)
	}
	if !strings.Contains(err.Error(), zlib.EnvDomainAuto) {
		t.Errorf("error = %v, want it to name %s", err, zlib.EnvDomainAuto)
	}
	if hits != 0 {
		t.Errorf("the pool answered %d requests, want no probing with automatic selection off", hits)
	}
}

// A pool domain that serves the EAPI probe and then refuses the login must not
// fail the sign-in: the next candidate answers it, and the saved account names
// the domain that did.
func TestLoginRotatesWhenThePoolDomainStopsAnswering(t *testing.T) {
	noLoginDomain(t)
	good := eapiLoginServer(t)

	var refused atomic.Int32
	broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case eapiProbePath:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"success":1,"domains":[]}`))
		case "/eapi/user/login":
			refused.Add(1)
			http.Error(w, "gateway down", http.StatusServiceUnavailable)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(broken.Close)
	useTestPool(t, broken.URL, good.URL)

	var out bytes.Buffer
	account, accepted, err := loginAccount(context.Background(), loginOptions{
		Email:    "reader@example.com",
		Password: "secret",
		Out:      &out,
		Err:      &out,
	})
	if err != nil {
		t.Fatalf("loginAccount() error = %v", err)
	}
	if !accepted {
		t.Fatal("loginAccount() reported the user backed out")
	}
	if refused.Load() == 0 {
		t.Fatal("the first pool domain never received the login request")
	}
	if account.Domain != good.URL {
		t.Errorf("account domain = %q, want the domain that answered %q", account.Domain, good.URL)
	}
	if account.DomainSource != config.DomainSourcePool {
		t.Errorf("account source = %q, want %q", account.DomainSource, config.DomainSourcePool)
	}
}

// A login failure names what fixed the domain and the one action that releases
// it. A pool pick is the pool's problem, so the text points at `zlib doctor`
// and never asks the user to set ZLIB_DOMAIN by hand.
func TestLoginFailureNamesThePin(t *testing.T) {
	noLoginDomain(t)
	dead := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "nope", http.StatusNotFound)
	}))
	t.Cleanup(dead.Close)

	t.Run("environment", func(t *testing.T) {
		noLoginDomain(t)
		t.Setenv(zlib.EnvDomain, dead.URL)
		err := loginEAPIFailure(t, dead.URL, config.DomainSourceUser)
		if !strings.Contains(err, "ZLIB_DOMAIN is set in the environment; unset it") {
			t.Fatalf("error = %q, want the environment pin and its release", err)
		}
	})

	t.Run("dotenv", func(t *testing.T) {
		noLoginDomain(t)
		path, err := globalDotEnvPath()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		content := zlib.EnvDomain + "=" + dead.URL + "\n"
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := loadDotEnv(); err != nil {
			t.Fatal(err)
		}
		message := loginEAPIFailure(t, dead.URL, config.DomainSourceUser)
		if !strings.Contains(message, "ZLIB_DOMAIN is set in "+path) || !strings.Contains(message, "choose Automatic") {
			t.Fatalf("error = %q, want the .env pin %s and the release", message, path)
		}
	})

	t.Run("domain flag", func(t *testing.T) {
		noLoginDomain(t)
		message := loginEAPIFailure(t, dead.URL, config.DomainSourceUser)
		if !strings.Contains(message, "--domain pinned "+dead.URL) {
			t.Fatalf("error = %q, want the flag named as the pin", message)
		}
	})

	t.Run("pool pick", func(t *testing.T) {
		noLoginDomain(t)
		message := loginEAPIFailure(t, dead.URL, config.DomainSourcePool)
		if strings.Contains(message, zlib.EnvDomain) {
			t.Fatalf("error = %q, want no advice to set %s", message, zlib.EnvDomain)
		}
		if !strings.Contains(message, "zlib doctor") {
			t.Fatalf("error = %q, want a pointer at `zlib doctor`", message)
		}
	})
}

// loginEAPIFailure runs the EAPI probe against an origin that does not serve it
// and returns the message, with the domain described as source says.
func loginEAPIFailure(t *testing.T, domain, source string) string {
	t.Helper()
	_, err := resolveEAPIDomain(context.Background(), loginDomainChoice(domain, source))
	if err == nil {
		t.Fatalf("resolveEAPIDomain(%q) accepted an origin without the EAPI", domain)
	}
	return err.Error()
}
