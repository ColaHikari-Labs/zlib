package config

import (
	"fmt"
	"testing"
	"time"
)

// A mark records a failed download so the pool can try that host later; the
// file keeps the newest marks and drops the rest.
func TestDomainFailures(t *testing.T) {
	useTempHome(t)
	base := time.Now().Add(-time.Hour)
	if err := UpdateConfig(func(c *Config) {
		for i := range 40 {
			// Newer with every step, so "newest kept" has a definite answer.
			c.MarkDomainFailure(fmt.Sprintf("host-%02d.example", i), base.Add(time.Duration(i)*time.Minute))
		}
	}); err != nil {
		t.Fatal(err)
	}

	loaded, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if got := len(loaded.DomainFailures); got != domainDemotionLimit {
		t.Fatalf("marks = %d, want the cap %d", got, domainDemotionLimit)
	}
	for i := range 8 {
		host := fmt.Sprintf("host-%02d.example", i)
		if at, ok := loaded.DomainFailures[host]; ok {
			t.Errorf("oldest mark %s survived at %v", host, at)
		}
	}
	for i := 8; i < 40; i++ {
		host := fmt.Sprintf("host-%02d.example", i)
		if _, ok := loaded.DomainFailures[host]; !ok {
			t.Errorf("newest mark %s was dropped", host)
		}
	}
}

// A mark older than a day no longer orders anything, so loading the file drops
// it instead of demoting a mirror that may have recovered.
func TestDomainFailuresExpireAfterADay(t *testing.T) {
	useTempHome(t)
	if err := UpdateConfig(func(c *Config) {
		c.DomainFailures = map[string]time.Time{
			"fresh.example": time.Now().Add(-time.Hour),
			"stale.example": time.Now().Add(-25 * time.Hour),
		}
	}); err != nil {
		t.Fatal(err)
	}

	loaded, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := loaded.DomainFailures["stale.example"]; ok {
		t.Error("a 25-hour-old mark survived a load")
	}
	if _, ok := loaded.DomainFailures["fresh.example"]; !ok {
		t.Error("a one-hour-old mark was dropped")
	}
}
