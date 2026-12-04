//go:build windows

package smtc

import (
	"errors"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"uika-resonance/internal/wrt"
)

func TestFactoryCacheBackoffAndPublishLatest(t *testing.T) {
	var cache, retryCache, conc factoryCache
	want, calls := wrt.NewObject(nil), 0
	load := func() (*wrt.Object, error) { calls++; return want, nil }
	if g1, err := cache.get(load); err != nil || g1 != want {
		t.Fatalf("first = (%v,%v)", g1, err)
	}
	if g2, err := cache.get(load); err != nil || g2 != want || calls != 1 {
		t.Fatalf("second = (%v,%v) calls=%d", g2, err, calls)
	}
	sentinel, attempts := errors.New("activation failed"), 0
	retryLoad := func() (*wrt.Object, error) {
		if attempts++; attempts == 1 {
			return nil, sentinel
		}
		return wrt.NewObject(nil), nil
	}
	if _, err := retryCache.get(retryLoad); !errors.Is(err, sentinel) {
		t.Fatalf("first err = %v", err)
	}
	if _, err := retryCache.get(retryLoad); err != nil || attempts != 2 {
		t.Fatalf("retry err=%v attempts=%d", err, attempts)
	}
	var cCalls atomic.Int64
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if got, err := conc.get(func() (*wrt.Object, error) { cCalls.Add(1); return want, nil }); err != nil || got != want {
				t.Errorf("concurrent = (%v,%v)", got, err)
			}
		})
	}
	wg.Wait()
	if cCalls.Load() != 1 {
		t.Fatalf("concurrent calls = %d", cCalls.Load())
	}

	w := NewWatcher(time.Second)
	b, t0 := idleBackoff{active: w.Interval, idle: w.IdleInterval, after: w.IdleAfter}, time.Unix(1000, 0)
	for s := 0; s < 60; s++ {
		if d, ch := b.observe(t0.Add(time.Duration(s)*time.Second), false); d != time.Second || ch {
			t.Fatalf("slowed at %ds: %s", s, d)
		}
	}
	if d, ch := b.observe(t0.Add(60*time.Second), false); d != DefaultIdleInterval || !ch {
		t.Fatalf("no backoff: %s", d)
	}
	if d, ch := b.observe(t0.Add(65*time.Second), true); d != time.Second || !ch {
		t.Fatalf("did not restore: %s", d)
	}
	slow := idleBackoff{active: 10 * time.Second, idle: DefaultIdleInterval, after: time.Minute}
	slow.observe(t0, false)
	if d, ch := slow.observe(t0.Add(time.Hour), false); d != 10*time.Second || ch {
		t.Fatalf("overrode slower interval: %s", d)
	}
	out := make(chan []Track, 1)
	out <- []Track{{Title: "stale"}}
	publishLatest(out, []Track{{Title: "current"}})
	if got := <-out; len(got) != 1 || got[0].Title != "current" {
		t.Fatalf("snapshot = %+v", got)
	}
}

func TestOptInLiveProbes(t *testing.T) {
	if os.Getenv("YOZORA_READONLY_THUMB_PROBE") != "1" && os.Getenv("YOZORA_READONLY_SMTC_PROBE") != "1" && os.Getenv("YOZORA_MEMLEAK_PROBE") != "1" {
		t.Skip("opt-in live probe")
	}
	m, err := Connect()
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if os.Getenv("YOZORA_MEMLEAK_PROBE") == "1" {
		var before, after runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&before)
		for range 300 {
			if _, err := m.Sessions(); err != nil {
				t.Fatal(err)
			}
			time.Sleep(20 * time.Millisecond)
		}
		runtime.GC()
		runtime.ReadMemStats(&after)
		if grew := float64(after.HeapAlloc-before.HeapAlloc) / 1e6; grew > 20 {
			t.Fatalf("heap grew %.2f MB", grew)
		}
		return
	}
	tracks, err := m.Sessions()
	if err != nil {
		t.Fatal(err)
	}
	for i, tr := range tracks {
		t.Logf("session %d: appID=%q classified=%q thumb=%v title_len=%d", i, tr.AppID, Classify(tr.AppID), tr.Thumb != nil, len(tr.Title))
		if os.Getenv("YOZORA_READONLY_THUMB_PROBE") == "1" && Classify(tr.AppID) == "browser" && tr.Thumb != nil {
			data, err := tr.Thumb()
			t.Logf("browser thumb bytes=%d err=%v", len(data), err)
		}
	}
}
