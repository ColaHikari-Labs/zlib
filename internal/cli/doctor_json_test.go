package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	zlib "github.com/heartleo/zlib/internal/zlib"
)

// doctorJSONStub makes the pool one local origin that answers as the Z-Library
// EAPI, so the command has a result to print without touching a mirror.
func doctorJSONStub(t *testing.T) string {
	t.Helper()
	clearDomainEnvironment(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/eapi/info/domains" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"success":1,"domains":[]}`))
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(server.Close)
	origin := strings.TrimSuffix(server.URL, "/")

	allow := parseAllowedDomain
	parseAllowedDomain = func(raw string) (string, error) { return raw, nil }
	t.Cleanup(func() { parseAllowedDomain = allow })

	previous := domainPool
	domainPool = func() []string { return []string{origin} }
	t.Cleanup(func() { domainPool = previous })
	return origin
}

// doctor --json keeps printing an array of probe results: a program that read
// the shape before still reads the same shape, and the selection line stays on
// the human surfaces.
func TestDoctorJSONKeepsTheArrayShape(t *testing.T) {
	origin := doctorJSONStub(t)

	out, err := executeRootForTest(t, "doctor", "--json")
	if err != nil {
		t.Fatalf("doctor --json error = %v", err)
	}
	var results []zlib.DomainCheck
	if err := json.Unmarshal([]byte(out), &results); err != nil {
		t.Fatalf("output is not a JSON array of checks: %v\n%s", err, out)
	}
	if len(results) != 1 || results[0].Domain != origin || results[0].Status != zlib.DomainStatusHealthy {
		t.Fatalf("results = %+v", results)
	}
	if strings.Contains(out, "Selection") {
		t.Errorf("the selection line leaked into the machine-readable output:\n%s", out)
	}

	// Array first, so a reader never has to guess between an object and a list.
	var shape []json.RawMessage
	if err := json.Unmarshal([]byte(out), &shape); err != nil {
		t.Fatalf("top-level JSON is not an array: %v", err)
	}
}
