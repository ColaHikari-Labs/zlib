package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"sync"
	"time"
)

// Config stores global CLI preferences.
type Config struct {
	Theme          string `json:"theme,omitempty"`
	LastLoginEmail string `json:"last_login_email,omitempty"`
	// UserMirrors are HTTPS origins the user trusts with their login in
	// addition to the built-in Z-Library domains.
	UserMirrors []string `json:"user_mirrors,omitempty"`
	// DomainFailures marks mirrors whose downloads failed, by host, with when
	// it happened. The marks order the pool so a mirror that just failed is
	// tried after the ones that did not; they never remove a candidate.
	DomainFailures map[string]time.Time `json:"domain_failures,omitempty"`
}

const (
	// domainDemotionLimit caps how many marks are kept. A mirror is a host, the
	// pool is small, and 32 leaves room for expired entries without growing the
	// file without bound.
	domainDemotionLimit = 32
	// domainDemotionTTL is how long a failed download keeps a mirror demoted.
	// A block is usually temporary, and a stale mark would punish a mirror that
	// recovered. internal/zlib ranks with the same span.
	domainDemotionTTL = 24 * time.Hour
)

// MarkDomainFailure records that a download from host failed at at.
func (c *Config) MarkDomainFailure(host string, at time.Time) {
	if host == "" {
		return
	}
	if c.DomainFailures == nil {
		c.DomainFailures = make(map[string]time.Time)
	}
	c.DomainFailures[host] = at.UTC()
	c.pruneDomainFailures(time.Now())
}

// ClearDomainFailure forgets one host's mark.
func (c *Config) ClearDomainFailure(host string) {
	delete(c.DomainFailures, host)
}

// pruneDomainFailures drops expired marks and keeps the newest
// domainDemotionLimit entries. It runs on load and on every write, so a file
// edited by hand cannot grow past the cap.
func (c *Config) pruneDomainFailures(now time.Time) {
	for host, at := range c.DomainFailures {
		if now.Sub(at) > domainDemotionTTL {
			delete(c.DomainFailures, host)
		}
	}
	if len(c.DomainFailures) <= domainDemotionLimit {
		return
	}
	hosts := make([]string, 0, len(c.DomainFailures))
	for host := range c.DomainFailures {
		hosts = append(hosts, host)
	}
	// Newest first, so the tail is what goes.
	sort.Slice(hosts, func(i, j int) bool {
		return c.DomainFailures[hosts[i]].After(c.DomainFailures[hosts[j]])
	})
	for _, host := range hosts[domainDemotionLimit:] {
		delete(c.DomainFailures, host)
	}
}

// ConfigPath is where config.json lives, for messages. Loading and saving
// report a missing home directory instead of using this path.
func ConfigPath() string { return shownPath("config.json") }

func LoadConfig() (Config, error) {
	path, err := file("config.json")
	if err != nil {
		return Config{}, err
	}
	data, err := readFile(path)
	if err != nil {
		return Config{}, err
	}
	var c Config
	if err := json.Unmarshal(data, &c); err != nil {
		return c, err
	}
	// A mark that old no longer orders anything, so it does not survive a load.
	c.pruneDomainFailures(time.Now())
	return c, nil
}

// UpdateConfig rewrites config.json with change applied, keeping every other
// field. A missing file starts empty. A file that exists but cannot be read is
// an error and is left alone: writing back only the changed field would erase
// the trusted mirrors and the rest of what the file holds.
var configMu sync.Mutex

func UpdateConfig(change func(*Config)) error {
	configMu.Lock()
	defer configMu.Unlock()
	c, err := LoadConfig()
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("could not read %s: %w", ConfigPath(), err)
	}
	change(&c)
	c.pruneDomainFailures(time.Now())
	return SaveConfig(c)
}

func SaveConfig(c Config) error {
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	path, err := file("config.json")
	if err != nil {
		return err
	}
	return writeFileAtomic(path, data)
}
