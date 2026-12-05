//go:build yozoradev

package detect

import (
	"database/sql"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite" // pure-Go SQLite driver, registered as "sqlite"
)

// openDB opens a tool's SQLite database read-only. Callers run a few indexed
// queries and close it; this app never writes to another tool's database.
func openDB(path string) (*sql.DB, error) {
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(path)}
	if vol := filepath.VolumeName(path); vol != "" {
		u.Path = "/" + filepath.ToSlash(path) // file:/C:/... for a drive path
	}
	q := url.Values{}
	q.Set("mode", "ro")
	q.Add("_pragma", "busy_timeout(250)")
	q.Add("_pragma", "query_only(1)")
	u.RawQuery = q.Encode()
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

// dbModTime is the newer of a database's own time and its write-ahead log's,
// since a database in WAL mode changes only its -wal file between checkpoints.
func dbModTime(path string) (time.Time, bool) {
	info, err := os.Stat(path)
	if err != nil {
		return time.Time{}, false
	}
	mod := info.ModTime()
	if w, err := os.Stat(path + "-wal"); err == nil && w.ModTime().After(mod) {
		mod = w.ModTime()
	}
	return mod, true
}

// recentDBs lists the databases matching the patterns that changed within
// window of now, newest first, at most n of them.
func recentDBs(patterns []string, now time.Time, window time.Duration, n int) []recentFile {
	var out []recentFile
	for _, pat := range patterns {
		// One folder read gives both the databases and their -wal files.
		base := filepath.Base(pat)
		all := listFiles(filepath.Join(filepath.Dir(pat), "*"))
		wal := map[string]time.Time{}
		for _, f := range all {
			if p, ok := strings.CutSuffix(f.path, "-wal"); ok {
				wal[p] = f.mod
			}
		}
		for _, f := range all {
			if ok, _ := filepath.Match(base, filepath.Base(f.path)); !ok {
				continue
			}
			if w, ok := wal[f.path]; ok && w.After(f.mod) {
				f.mod = w
			}
			if now.Sub(f.mod) <= window {
				out = append(out, f)
			}
		}
	}
	sortNewest(out)
	return out[:min(len(out), n)]
}

// fileURIFolder turns a file:/// URI into a folder name.
func fileURIFolder(uri string) string {
	p := strings.TrimPrefix(uri, "file://")
	if s, err := url.PathUnescape(p); err == nil {
		p = s
	}
	return folderName(p)
}

// ---- protobuf wire format, enough to read a few known fields ----

func pbVarint(b []byte) (uint64, int) {
	var v uint64
	for i := 0; i < len(b) && i < 10; i++ {
		v |= uint64(b[i]&0x7f) << (7 * i)
		if b[i] < 0x80 {
			return v, i + 1
		}
	}
	return 0, 0
}

// pbFields calls fn for each top-level field of a message. It stops at the
// first malformed field or when fn returns false.
func pbFields(b []byte, fn func(num int, wire int, val []byte, n uint64) bool) {
	for len(b) > 0 {
		key, k := pbVarint(b)
		if k == 0 {
			return
		}
		b = b[k:]
		num, wire := int(key>>3), int(key&7)
		if num == 0 {
			return
		}
		switch wire {
		case 0:
			v, n := pbVarint(b)
			if n == 0 {
				return
			}
			b = b[n:]
			if !fn(num, wire, nil, v) {
				return
			}
		case 1, 5:
			size := 8
			if wire == 5 {
				size = 4
			}
			if len(b) < size {
				return
			}
			b = b[size:]
		case 2:
			l, n := pbVarint(b)
			if n == 0 || uint64(len(b)-n) < l {
				return
			}
			val := b[n : n+int(l)]
			b = b[n+int(l):]
			if !fn(num, wire, val, 0) {
				return
			}
		default:
			return
		}
	}
}

// pbBytes returns the first length-delimited value at the field path.
func pbBytes(b []byte, path ...int) ([]byte, bool) {
	for i, num := range path {
		var found []byte
		ok := false
		pbFields(b, func(n, wire int, val []byte, _ uint64) bool {
			if n == num && wire == 2 {
				found, ok = val, true
				return false
			}
			return true
		})
		if !ok {
			return nil, false
		}
		if i == len(path)-1 {
			return found, true
		}
		b = found
	}
	return nil, false
}

func pbString(b []byte, path ...int) string {
	v, _ := pbBytes(b, path...)
	return string(v)
}
