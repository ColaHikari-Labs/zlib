package config

import "testing"

// A session written before domain_source existed has no recorded intent, so it
// must read as pool-chosen. Reading it as the user's choice would pin every
// existing install to the domain that may be the one that stopped answering.
func TestLoadSessionResolvesAMissingDomainSourceToPool(t *testing.T) {
	tests := []struct {
		name string
		body string
		want string
	}{
		{
			name: "no field at all",
			body: `{"cookies":{"remix_userid":"1"},"domain":"https://z-lib.gd"}`,
			want: DomainSourcePool,
		},
		{
			name: "user",
			body: `{"cookies":{"remix_userid":"1"},"domain":"https://z-lib.gd","domain_source":"user"}`,
			want: DomainSourceUser,
		},
		{
			name: "pool",
			body: `{"cookies":{"remix_userid":"1"},"domain":"https://z-lib.gd","domain_source":"pool"}`,
			want: DomainSourcePool,
		},
		{
			name: "an unknown value is treated as absent",
			body: `{"cookies":{"remix_userid":"1"},"domain":"https://z-lib.gd","domain_source":"mirror"}`,
			want: DomainSourcePool,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			useTempHome(t)
			writeRawSession(t, tt.body)

			session, err := LoadSession()
			if err != nil {
				t.Fatalf("LoadSession() error = %v", err)
			}
			if session.DomainSource != tt.want {
				t.Fatalf("DomainSource = %q, want %q", session.DomainSource, tt.want)
			}
			if session.Domain != "https://z-lib.gd" {
				t.Fatalf("Domain = %q, want it kept", session.Domain)
			}
		})
	}
}

// A save round-trips the field, so a pin survives a restart.
func TestSaveSessionKeepsTheDomainSource(t *testing.T) {
	useTempHome(t)
	if err := SaveSession(Session{Domain: "https://z-lib.gd", DomainSource: DomainSourceUser}); err != nil {
		t.Fatal(err)
	}
	session, err := LoadSession()
	if err != nil {
		t.Fatal(err)
	}
	if session.DomainSource != DomainSourceUser {
		t.Fatalf("DomainSource = %q, want %q", session.DomainSource, DomainSourceUser)
	}
}
