package zlib

import "strings"

const (
	DefaultDomain = "https://z-lib.gd"
	TorDomain     = "http://bookszlibb74ugqojhzhg2a63w5i2atv5bqarulgczawnbmsb6s6qead.onion"
	EnvProxy      = "ZLIB_PROXY"
	EnvRetries    = "ZLIB_DOWNLOAD_RETRIES"
)

// CurrentDefaultDomain is the domain a new client starts from before anything
// selects or sets one. Every command replaces it from the pool, so it is only
// the last resort of a library caller that names no domain at all. Nothing in
// the environment decides it: a named domain would pin the client to one
// mirror, which is exactly what automatic selection exists to avoid.
func CurrentDefaultDomain() string {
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
