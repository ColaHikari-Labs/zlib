package zlib

import (
	"sync"
	"testing"
	"time"
)

// The domain is read on every request and written when a rotation moves, so a
// read must never race a write. Run with -race: a missing lock fails here.
func TestConcurrentDomainReadAndWrite(t *testing.T) {
	client := NewClient()
	client.SetDomain("https://z-lib.gd")

	origins := []string{"https://z-lib.sk", "https://z-lib.gl", "https://zlib.bz"}
	var wg sync.WaitGroup

	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			client.SetDomain(origins[i%len(origins)])
		}
	}()

	readers := 4
	for i := 0; i < readers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				if client.Domain() == "" {
					t.Error("Domain() returned an empty origin mid-rotation")
					return
				}
			}
		}()
	}

	wg.Wait()
	if got := client.Domain(); got != origins[199%len(origins)] {
		t.Fatalf("Domain() = %q after the last SetDomain, want %q", got, origins[199%len(origins)])
	}
}

// The pool, the checks and the failed set are written by a run and read by the
// ranker; they share one lock for the same reason.
func TestConcurrentDomainPoolState(t *testing.T) {
	client := NewClient()
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			client.SetDomainPool([]string{"https://z-lib.gd", "https://z-lib.sk"})
			client.SetDomainDemotions(map[string]time.Time{"z-lib.sk": time.Now()})
			_ = client.rotationCandidates()
			client.markDomainFailed("https://z-lib.sk")
		}
	}()
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			_ = client.rotationCandidates()
		}
	}()
	wg.Wait()
}
