package zlib

import (
	"net/http"
	"net/url"
	"testing"
)

func TestExtensionString(t *testing.T) {
	tests := []struct {
		ext  Extension
		want string
	}{
		{ExtPDF, "PDF"},
		{ExtEPUB, "EPUB"},
		{ExtDJVU, "DJVU"},
	}
	for _, tt := range tests {
		if got := tt.ext.String(); got != tt.want {
			t.Errorf("Extension.String() = %q, want %q", got, tt.want)
		}
	}
}

func TestOrderOptionString(t *testing.T) {
	tests := []struct {
		opt  OrderOption
		want string
	}{
		{OrderPopular, "popular"},
		{OrderNewest, "date_created"},
		{OrderRecent, "date_updated"},
	}
	for _, tt := range tests {
		if got := tt.opt.String(); got != tt.want {
			t.Errorf("OrderOption.String() = %q, want %q", got, tt.want)
		}
	}
}

func TestCurrentDefaultDomainFallsBackToTheBuiltIn(t *testing.T) {
	t.Setenv(EnvDomain, "")

	if got := CurrentDefaultDomain(); got != DefaultDomain {
		t.Fatalf("CurrentDefaultDomain() = %q, want %q", got, DefaultDomain)
	}
}

func TestCurrentDefaultDomainTrimsTrailingSlash(t *testing.T) {
	t.Setenv(EnvDomain, "https://z-lib.sk/")

	if got := CurrentDefaultDomain(); got != "https://z-lib.sk" {
		t.Fatalf("CurrentDefaultDomain() = %q, want %q", got, "https://z-lib.sk")
	}
}

func TestCurrentDefaultDomainReadsEnvAtCallTime(t *testing.T) {
	// The CLI loads .env after every package init() has run, so the value must
	// be picked up here and not snapshotted at init time.
	t.Setenv(EnvDomain, "https://mirror.invalid/")

	if got := CurrentDefaultDomain(); got != "https://mirror.invalid" {
		t.Fatalf("CurrentDefaultDomain() = %q, want %q", got, "https://mirror.invalid")
	}
	if got := NewClient().Domain(); got != "https://mirror.invalid" {
		t.Fatalf("NewClient().Domain() = %q, want %q", got, "https://mirror.invalid")
	}
}

func TestCurrentDefaultDomainIgnoresABlankEnv(t *testing.T) {
	t.Setenv(EnvDomain, "   ")

	if got := CurrentDefaultDomain(); got != DefaultDomain {
		t.Fatalf("CurrentDefaultDomain() = %q, want the built-in %q", got, DefaultDomain)
	}
}

func TestNewClientAppliesProxyFromEnv(t *testing.T) {
	t.Setenv(EnvProxy, "http://127.0.0.1:7890")

	client := NewClient()

	transport, ok := client.httpClient.Transport.(*http.Transport)
	if !ok || transport == nil {
		t.Fatal("expected http transport to be configured from proxy env")
	}

	reqURL, err := url.Parse("https://example.com")
	if err != nil {
		t.Fatalf("failed to parse request url: %v", err)
	}

	proxyURL, err := transport.Proxy(&http.Request{URL: reqURL})
	if err != nil {
		t.Fatalf("proxy func returned error: %v", err)
	}
	if proxyURL == nil || proxyURL.String() != "http://127.0.0.1:7890" {
		t.Fatalf("proxy url = %v, want %q", proxyURL, "http://127.0.0.1:7890")
	}
}
