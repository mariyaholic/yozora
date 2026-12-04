package logfile

import (
	"os"
	"strings"
	"sync"
)

type Writer struct {
	path string
	max  int64
	mu   sync.Mutex
	f    *os.File
	size int64
}

func Open(path string, max int64) (*Writer, error) {
	w := &Writer{path: path, max: max}
	if st, err := os.Stat(path); err == nil && st.Size() > max {
		_ = os.Rename(path, path+".1")
	}
	if err := w.open(); err != nil {
		return nil, err
	}
	return w, nil
}

func (w *Writer) open() error {
	f, err := os.OpenFile(w.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return err
	}
	w.f, w.size = f, st.Size()
	return nil
}

func (w *Writer) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f != nil && w.size > 0 && w.size+int64(len(p)) > w.max {
		_ = w.f.Close()
		w.f = nil
		_ = os.Rename(w.path, w.path+".1")
		_ = w.open()
	}
	if w.f == nil {
		if err := w.open(); err != nil {
			return 0, err
		}
	}
	n, err := w.f.Write(p)
	w.size += int64(n)
	return n, err
}

func (w *Writer) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f == nil {
		return nil
	}
	err := w.f.Close()
	w.f = nil
	return err
}

var Levels = []string{"debug", "info", "warn", "error", "off"}

type Level struct {
	File, Source bool
}

func ParseLevel(s string) (Level, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "debug":
		return Level{File: true, Source: true}, true
	case "", "info", "warn", "error":
		return Level{File: true}, true
	case "off":
		return Level{}, true
	default:
		return Level{File: true}, false
	}
}
