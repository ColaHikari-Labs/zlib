package config

import (
	"errors"
	"fmt"
	"strings"
)

// ErrUnknownAccount means no saved account carries the requested label.
var ErrUnknownAccount = errors.New("no saved account with that label")

// userIDCookie identifies a Z-Library account. The value is stable across
// logins and independent of the label or the email the user signs in with, so
// it is what an upsert matches on.
const userIDCookie = "remix_userid"

// Account is one saved sign-in, as stored in session.json.
type Account struct {
	Label   string            `json:"label,omitempty"`
	Email   string            `json:"email,omitempty"`
	Cookies map[string]string `json:"cookies"`
	Domain  string            `json:"domain"`
	// DomainSource is DomainSourceUser or DomainSourcePool for the domain this
	// account signed in on, so switching to it restores the same policy.
	DomainSource string `json:"domain_source,omitempty"`
	Mode         string `json:"mode,omitempty"`
}

// UserID is the account's stable identity, empty when the cookies lack one.
func (a Account) UserID() string { return strings.TrimSpace(a.Cookies[userIDCookie]) }

// DisplayLabel is what a list shows: the label, else the email, else the id.
func (a Account) DisplayLabel() string {
	switch {
	case strings.TrimSpace(a.Label) != "":
		return strings.TrimSpace(a.Label)
	case strings.TrimSpace(a.Email) != "":
		return strings.TrimSpace(a.Email)
	case a.UserID() != "":
		return a.UserID()
	}
	return "account"
}

// source is the account's domain policy, pool-chosen when the account predates
// the field.
func (a Account) source() string {
	if a.DomainSource == DomainSourceUser {
		return DomainSourceUser
	}
	return DomainSourcePool
}

// sameAccount reports whether two entries are the same Z-Library sign-in. The
// id is authoritative; without one (an imported cookie set that lacks it, or a
// fixture) only an equal label can identify the account.
func (a Account) sameAccount(b Account) bool {
	if id := a.UserID(); id != "" && b.UserID() != "" {
		return id == b.UserID()
	}
	return a.Label != "" && strings.EqualFold(a.Label, b.Label)
}

// ActiveAccount is the account the top-level session fields hold.
func (s Session) ActiveAccount() Account {
	return Account{
		Label:        strings.TrimSpace(s.Label),
		Email:        strings.TrimSpace(s.Email),
		Cookies:      s.Cookies,
		Domain:       s.Domain,
		DomainSource: s.DomainSource,
		Mode:         s.Mode,
	}
}

// SavedAccounts lists the active account first, then the inactive ones in
// most-recently-used order.
func (s Session) SavedAccounts() []Account {
	active := s.ActiveAccount()
	var out []Account
	if len(active.Cookies) > 0 {
		out = append(out, active)
	}
	return append(out, s.inactiveAccounts(active)...)
}

// HasAccounts reports whether any account is saved.
func (s Session) HasAccounts() bool { return len(s.SavedAccounts()) > 0 }

// inactiveAccounts returns the stored list without entries that duplicate the
// active account or carry no cookies. A hand-edited or merged file can contain
// both; treating them as separate candidates would download twice with one
// account under two names.
func (s Session) inactiveAccounts(active Account) []Account {
	out := make([]Account, 0, len(s.Accounts))
	for _, a := range s.Accounts {
		if len(a.Cookies) == 0 {
			continue
		}
		if len(active.Cookies) > 0 && a.sameAccount(active) {
			continue
		}
		out = append(out, a)
	}
	return out
}

// UpsertAccount saves a freshly signed-in account and makes it active, keeping
// every other account. Signing in again to a saved account replaces it rather
// than adding a duplicate, and the label it already had is kept unless the
// caller supplies one.
func (s *Session) UpsertAccount(a Account) (Account, error) {
	if len(a.Cookies) == 0 {
		return Account{}, errors.New("cannot save an account without cookies")
	}
	a.Label = strings.TrimSpace(a.Label)
	a.Email = strings.TrimSpace(a.Email)

	active := s.ActiveAccount()
	// The previous active account returns to the list, unless the account
	// being saved is that same account.
	var others []Account
	if len(active.Cookies) > 0 && !a.sameAccount(active) {
		others = append(others, active)
	}
	for _, other := range s.inactiveAccounts(active) {
		if a.sameAccount(other) {
			continue
		}
		others = append(others, other)
	}

	if a.Label == "" {
		if match, ok := s.findAccount(a); ok && match.Label != "" {
			a.Label = match.Label
		} else {
			a.Label = a.defaultLabel(len(others) + 1)
		}
	}
	a.Label = uniqueLabel(a.Label, others)

	s.Label, s.Email = a.Label, a.Email
	s.Cookies, s.Domain, s.Mode = a.Cookies, a.Domain, a.Mode
	s.DomainSource = a.source()
	s.Accounts = others
	return a, nil
}

// UseAccount makes a saved account active, moving the previously active one
// into the list ahead of the others.
func (s *Session) UseAccount(label string) (Account, error) {
	label = strings.TrimSpace(label)
	active := s.ActiveAccount()
	if label != "" && strings.EqualFold(active.DisplayLabel(), label) {
		return active, nil
	}
	for i, a := range s.Accounts {
		if !strings.EqualFold(a.DisplayLabel(), label) && !strings.EqualFold(a.Label, label) {
			continue
		}
		rest := make([]Account, 0, len(s.Accounts))
		rest = append(rest, s.Accounts[:i]...)
		rest = append(rest, s.Accounts[i+1:]...)
		if len(active.Cookies) > 0 {
			rest = append([]Account{active}, rest...)
		}
		s.Label, s.Email = a.Label, a.Email
		s.Cookies, s.Domain, s.Mode = a.Cookies, a.Domain, a.Mode
		s.DomainSource = a.source()
		s.Accounts = rest
		return a, nil
	}
	return Account{}, fmt.Errorf("%w: %s", ErrUnknownAccount, label)
}

// RemoveAccount deletes one account and reports how many remain. Removing the
// active account promotes the most recently used remaining one.
func (s *Session) RemoveAccount(label string) (int, error) {
	label = strings.TrimSpace(label)
	if label == "" {
		return len(s.SavedAccounts()), fmt.Errorf("%w: a label is required", ErrUnknownAccount)
	}
	active := s.ActiveAccount()
	if len(active.Cookies) > 0 && strings.EqualFold(active.DisplayLabel(), label) {
		if len(s.inactiveAccounts(active)) == 0 {
			*s = Session{}
			return 0, nil
		}
		rest := s.inactiveAccounts(active)
		next := rest[0]
		s.Label, s.Email = next.Label, next.Email
		s.Cookies, s.Domain, s.Mode = next.Cookies, next.Domain, next.Mode
		s.Accounts = rest[1:]
		return len(s.Accounts) + 1, nil
	}
	for i, a := range s.Accounts {
		if !strings.EqualFold(a.DisplayLabel(), label) && !strings.EqualFold(a.Label, label) {
			continue
		}
		s.Accounts = append(append([]Account{}, s.Accounts[:i]...), s.Accounts[i+1:]...)
		remaining := len(s.Accounts)
		if len(active.Cookies) > 0 {
			remaining++
		}
		return remaining, nil
	}
	return len(s.SavedAccounts()), fmt.Errorf("%w: %s", ErrUnknownAccount, label)
}

// findAccount returns the saved entry for a, when one matches.
func (s Session) findAccount(a Account) (Account, bool) {
	if active := s.ActiveAccount(); len(active.Cookies) > 0 && a.sameAccount(active) {
		return active, true
	}
	for _, other := range s.Accounts {
		if a.sameAccount(other) {
			return other, true
		}
	}
	return Account{}, false
}

// normalize drops entries that cannot be used and gives every saved account a
// label, without rewriting the file: a session merged or edited by hand still
// loads into something the pool can work with.
func (s *Session) normalize() {
	active := s.ActiveAccount()
	taken := make([]Account, 0, len(s.Accounts)+1)
	if len(active.Cookies) > 0 {
		if active.Label == "" {
			active.Label = active.defaultLabel(1)
			s.Label = active.Label
		}
		taken = append(taken, active)
	}
	kept := make([]Account, 0, len(s.Accounts))
	for _, a := range s.Accounts {
		if len(a.Cookies) == 0 {
			continue
		}
		if len(active.Cookies) > 0 && a.sameAccount(active) {
			continue
		}
		if strings.TrimSpace(a.Label) == "" {
			a.Label = a.defaultLabel(len(kept) + 2)
		}
		a.Label = uniqueLabel(a.Label, taken)
		taken = append(taken, a)
		kept = append(kept, a)
	}
	s.Accounts = kept
}

func (a Account) defaultLabel(number int) string {
	if a.Email != "" {
		return a.Email
	}
	if id := a.UserID(); id != "" {
		return id
	}
	return fmt.Sprintf("account-%d", number)
}

// uniqueLabel returns base, or base with the first free "-N" suffix. Labels
// are compared without case so "Work" and "work" do not become two accounts.
func uniqueLabel(base string, taken []Account) string {
	base = strings.TrimSpace(base)
	if base == "" {
		base = "account"
	}
	used := func(label string) bool {
		for _, a := range taken {
			if strings.EqualFold(strings.TrimSpace(a.Label), label) {
				return true
			}
		}
		return false
	}
	if !used(base) {
		return base
	}
	for n := 2; ; n++ {
		candidate := fmt.Sprintf("%s-%d", base, n)
		if !used(candidate) {
			return candidate
		}
	}
}
