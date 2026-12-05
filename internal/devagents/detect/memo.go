//go:build yozoradev

package detect

import (
	"sync"
	"time"
)

// memo keeps the last reading of each session file or database, so a file
// that has not changed since the previous poll is not read again.
var memo = struct {
	sync.Mutex
	m map[string]memoEntry
}{m: map[string]memoEntry{}}

type memoEntry struct {
	mod  time.Time
	seen time.Time
	s    Session
	ok   bool
}

// remember returns the reading of key at mod, calling read only when key is
// new or its mod time changed. Entries unused for an hour are dropped.
func remember(key string, mod time.Time, read func() (Session, bool)) (Session, bool) {
	now := time.Now()
	memo.Lock()
	e, hit := memo.m[key]
	memo.Unlock()
	if !hit || !e.mod.Equal(mod) {
		e.s, e.ok = read()
		e.mod = mod
	}
	e.seen = now
	memo.Lock()
	memo.m[key] = e
	for k, v := range memo.m {
		if now.Sub(v.seen) > time.Hour {
			delete(memo.m, k)
		}
	}
	memo.Unlock()
	return e.s, e.ok
}

// cachedRead reads one session file through the memo.
func cachedRead(read func(string, time.Time) (Session, bool), path string, mod time.Time) (Session, bool) {
	return remember(path, mod, func() (Session, bool) { return read(path, mod) })
}
