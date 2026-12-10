package config

import "testing"

// A session written before the pool existed carries a domain_source field. It
// still loads: the field stopped meaning anything, and its domain is simply the
// one the next run starts from.
func TestLoadSessionIgnoresAnOldDomainField(t *testing.T) {
	useTempHome(t)
	writeRawSession(t, `{
  "cookies": {"remix_userid": "1", "remix_userkey": "k"},
  "domain": "https://z-lib.gd",
  "domain_source": "user",
  "label": "main",
  "accounts": [
    {
      "label": "second",
      "email": "reader@example.com",
      "cookies": {"remix_userid": "2", "remix_userkey": "k2"},
      "domain": "https://z-lib.sk",
      "domain_source": "pool"
    }
  ]
}`)

	session, err := LoadSession()
	if err != nil {
		t.Fatalf("LoadSession() error = %v", err)
	}
	if session.Domain != "https://z-lib.gd" {
		t.Errorf("Domain = %q, want the saved one", session.Domain)
	}
	if session.Label != "main" {
		t.Errorf("Label = %q, want main", session.Label)
	}
	var second bool
	for _, account := range session.SavedAccounts() {
		if account.Label == "second" && account.Domain == "https://z-lib.sk" {
			second = true
		}
	}
	if !second {
		t.Fatalf("accounts = %+v, want the saved second account", session.SavedAccounts())
	}
}

// Saving the loaded session drops the dead field without touching the rest.
func TestSaveSessionDropsAnOldDomainField(t *testing.T) {
	useTempHome(t)
	writeRawSession(t, `{"domain": "https://z-lib.gd", "domain_source": "user"}`)

	session, err := LoadSession()
	if err != nil {
		t.Fatal(err)
	}
	if err := SaveSession(session); err != nil {
		t.Fatal(err)
	}
	path, err := file("session.json")
	if err != nil {
		t.Fatal(err)
	}
	data, err := readFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if containsField(string(data), `"domain_source"`) {
		t.Errorf("saved session still carries the dead field: %s", data)
	}
	if !containsField(string(data), `"domain"`) {
		t.Errorf("saved session lost its domain: %s", data)
	}
}

func containsField(body, field string) bool {
	for i := 0; i+len(field) <= len(body); i++ {
		if body[i:i+len(field)] == field {
			return true
		}
	}
	return false
}
