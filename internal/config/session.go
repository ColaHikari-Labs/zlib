package config

import (
	"encoding/json"
	"errors"
	"os"
)

type Session struct {
	Cookies map[string]string `json:"cookies"`
	// Domain is the mirror the last run ended on. It is where the next run
	// starts, and automatic selection moves off it when it stops answering.
	Domain string `json:"domain"`
	Mode   string `json:"mode,omitempty"`
	Label  string `json:"label,omitempty"`
	Email  string `json:"email,omitempty"`
	// Accounts holds every saved account except the active one, which stays in
	// the fields above. Keeping the active account there means a file written
	// before accounts existed still loads, and an older binary ignores the
	// list instead of losing its login.
	Accounts []Account `json:"accounts,omitempty"`
}

// SessionPath is where session.json lives, for messages. Loading, saving and
// removing report a missing home directory instead of using this path.
func SessionPath() string { return shownPath("session.json") }

func LoadSession() (Session, error) {
	path, err := file("session.json")
	if err != nil {
		return Session{}, err
	}
	data, err := readFile(path)
	if err != nil {
		return Session{}, err
	}
	var s Session
	if err := json.Unmarshal(data, &s); err != nil {
		return s, err
	}
	s.normalize()
	return s, nil
}

// RemoveSession deletes the saved session and reports whether a file existed.
func RemoveSession() (bool, error) {
	path, err := file("session.json")
	if err != nil {
		return false, err
	}
	err = removeFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

func SaveSession(s Session) error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	path, err := file("session.json")
	if err != nil {
		return err
	}
	return writeFileAtomic(path, data)
}
