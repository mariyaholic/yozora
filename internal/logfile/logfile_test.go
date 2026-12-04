package logfile

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestWriterRotationOpenOversizeAndLevels(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	w, err := Open(path, 100)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	line := append(bytes.Repeat([]byte("a"), 39), '\n')
	for range 2 {
		if _, err := w.Write(line); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(path + ".1"); !os.IsNotExist(err) {
		t.Fatal("rotated early")
	}
	marker := append(bytes.Repeat([]byte("b"), 39), '\n')
	_, _ = w.Write(marker)
	old, _ := os.ReadFile(path + ".1")
	cur, _ := os.ReadFile(path)
	if len(old) != 80 || !bytes.Equal(cur, marker) {
		t.Fatalf("first rotation: old=%d cur=%q", len(old), cur)
	}
	for range 2 {
		_, _ = w.Write(line)
	}
	old, _ = os.ReadFile(path + ".1")
	cur, _ = os.ReadFile(path)
	if matches, _ := filepath.Glob(path + "*"); !bytes.HasPrefix(old, marker) || len(old) != 80 || len(cur) != 40 || len(matches) != 2 {
		t.Fatalf("second rotation: old=%d cur=%d files=%v", len(old), len(cur), matches)
	}

	big, small := filepath.Join(dir, "big.log"), filepath.Join(dir, "small.log")
	_ = os.WriteFile(big, bytes.Repeat([]byte("x"), 200), 0o644)
	if wb, err := Open(big, 100); err != nil {
		t.Fatal(err)
	} else {
		wb.Close()
	}
	if st, err := os.Stat(big + ".1"); err != nil || st.Size() != 200 {
		t.Fatal("oversized not rotated at open")
	}
	_ = os.WriteFile(small, []byte("old\n"), 0o644)
	if ws, err := Open(small, 100); err != nil {
		t.Fatal(err)
	} else {
		_, _ = ws.Write([]byte("new\n"))
		ws.Close()
	}
	if b, _ := os.ReadFile(small); string(b) != "old\nnew\n" {
		t.Fatalf("append = %q", b)
	}
	single := filepath.Join(dir, "single.log")
	if wo, err := Open(single, 10); err != nil {
		t.Fatal(err)
	} else {
		long := bytes.Repeat([]byte("z"), 50)
		_, _ = wo.Write(long)
		wo.Close()
		if b, _ := os.ReadFile(single); !bytes.Equal(b, long) {
			t.Fatal("oversized write dropped")
		}
	}
	for _, tc := range []struct {
		in                    string
		file, src, recognized bool
	}{{"info", true, false, true}, {"", true, false, true}, {" DEBUG ", true, true, true}, {"warn", true, false, true}, {"error", true, false, true}, {"off", false, false, true}, {"verbose", true, false, false}} {
		if lv, ok := ParseLevel(tc.in); lv.File != tc.file || lv.Source != tc.src || ok != tc.recognized {
			t.Errorf("ParseLevel(%q) = %+v %v", tc.in, lv, ok)
		}
	}
}
