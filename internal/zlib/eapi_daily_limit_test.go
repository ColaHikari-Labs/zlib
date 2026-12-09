package zlib

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The download pool decides whether to try another account from this sentinel;
// the server's wording must survive for the single-account message.
func TestEAPIClassifiesDailyLimit(t *testing.T) {
	for _, message := range []string{
		"Daily download limit reached",
		"You have reached today's download limit",
		"Daily downloads limit",
	} {
		t.Run(message, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusForbidden)
				fmt.Fprintf(w, `{"success":0,"error":%q}`, message)
			}))
			defer server.Close()
			client := NewClient(WithDomain(server.URL))
			client.SetCookies(map[string]string{"remix_userid": "1", "remix_userkey": "FAKE"})

			_, err := client.SavedBooks(1)
			if !errors.Is(err, ErrDailyLimit) {
				t.Fatalf("error = %v, want ErrDailyLimit", err)
			}
			if !strings.Contains(err.Error(), message) {
				t.Errorf("error = %v, want the server message kept", err)
			}
		})
	}
}

// A rejection that only mentions a limit is not a daily quota: rotating
// accounts would not help and would hide the real error.
func TestEAPIDoesNotClassifyOtherLimitsAsDailyQuota(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `{"success":0,"error":"File size limit exceeded"}`)
	}))
	defer server.Close()
	client := NewClient(WithDomain(server.URL))
	client.SetCookies(map[string]string{"remix_userid": "1", "remix_userkey": "FAKE"})

	if _, err := client.SavedBooks(1); errors.Is(err, ErrDailyLimit) {
		t.Fatalf("error = %v, want it left unclassified", err)
	}
}
