package zlib

import (
	"os"
	"strings"
)

const (
	DefaultDomain = "https://z-lib.gd"
	TorDomain     = "http://bookszlibb74ugqojhzhg2a63w5i2atv5bqarulgczawnbmsb6s6qead.onion"
	EnvDomain     = "ZLIB_DOMAIN"
	// EnvDomainAuto turns automatic domain selection off when it is set to a
	// false value; unset or true leaves it on.
	EnvDomainAuto = "ZLIB_DOMAIN_AUTO"
	EnvProxy      = "ZLIB_PROXY"
	EnvRetries    = "ZLIB_DOWNLOAD_RETRIES"
)

// CurrentDefaultDomain resolves the domain new clients start from:
// ZLIB_DOMAIN > DefaultDomain. The pool replaces any package-wide override, so
// a caller chooses a domain per client instead.
//
// ZLIB_DOMAIN is read on every call rather than in an init function: the CLI
// loads .env after all init functions have run, so an init-time read would
// never observe a .env-supplied value.
func CurrentDefaultDomain() string {
	if domain := normalizeDomain(os.Getenv(EnvDomain)); domain != "" {
		return domain
	}
	return DefaultDomain
}

func normalizeDomain(domain string) string {
	return strings.TrimRight(strings.TrimSpace(domain), "/")
}

func absolutizeURL(base, href string) string {
	if href == "" {
		return ""
	}
	if isAbsoluteURL(href) {
		return href
	}
	return base + href
}

func isAbsoluteURL(rawURL string) bool {
	return strings.HasPrefix(rawURL, "http://") || strings.HasPrefix(rawURL, "https://")
}
