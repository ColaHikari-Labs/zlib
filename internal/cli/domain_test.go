package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	zlib "github.com/heartleo/zlib/internal/zlib"
)

// zlib domain --json must report the choice, every candidate with its reason and
// every check, so a script can see why a domain was or was not selected.
func TestDomainCommandPrintsTheSelectionAsJSON(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv(zlib.EnvDomain, "")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/eapi/info/domains" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"success":1,"domains":[]}`)
	}))
	defer server.Close()

	previous := domainPool
	domainPool = func() []string { return []string{server.URL} }
	t.Cleanup(func() { domainPool = previous })

	out, err := executeRootForTest(t, "domain", "--json")
	if err != nil {
		t.Fatalf("domain --json error = %v", err)
	}
	var report domainReport
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatalf("output is not JSON: %v\n%s", err, out)
	}
	if report.Domain != server.URL {
		t.Errorf("domain = %q, want %q", report.Domain, server.URL)
	}
	if report.Remembered {
		t.Error("remembered = true, want a probed selection")
	}
	if len(report.Candidates) != 1 || report.Candidates[0].Reason != zlib.DomainReasonSelected {
		t.Errorf("candidates = %+v, want one selected candidate", report.Candidates)
	}
	if len(report.Checks) != 1 {
		t.Fatalf("checks = %+v, want one per candidate", report.Checks)
	}
	if !report.Checks[0].ZLibEAPI || report.Checks[0].Status != string(zlib.DomainStatusHealthy) {
		t.Errorf("check = %+v, want a healthy Z-Library EAPI answer", report.Checks[0])
	}
}
