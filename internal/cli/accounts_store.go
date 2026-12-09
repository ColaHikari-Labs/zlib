package cli

import (
	"errors"
	"fmt"
	"os"

	"github.com/heartleo/zlib/internal/config"
)

// This file keeps the account pool in the saved session. Everything that signs
// in goes through saveAccount, so `zlib login`, `zlib accounts add`, a cookie
// import and the shell login all upsert the same way.

// saveAccount adds or replaces a signed-in account and makes it active.
func saveAccount(a config.Account) (config.Account, error) {
	session, err := config.LoadSession()
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		// Writing back an empty session would erase the other accounts.
		return config.Account{}, fmt.Errorf("could not read %s: %w", config.SessionPath(), err)
	}
	saved, err := session.UpsertAccount(a)
	if err != nil {
		return config.Account{}, err
	}
	if err := config.SaveSession(session); err != nil {
		return config.Account{}, fmt.Errorf("failed to save session: %w", err)
	}
	return saved, nil
}

// savedAccounts returns the pool in most-recently-used order, or nil when the
// user is not signed in.
func savedAccounts() []config.Account {
	session, err := config.LoadSession()
	if err != nil {
		return nil
	}
	return session.SavedAccounts()
}
