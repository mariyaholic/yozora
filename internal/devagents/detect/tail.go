//go:build yozoradev

package detect

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// readTail returns the complete lines in the last n bytes of the file, oldest first.
func readTail(path string, n int64) ([][]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	off := max(info.Size()-n, 0)
	buf := make([]byte, info.Size()-off)
	if _, err := f.ReadAt(buf, off); err != nil && err != io.EOF {
		return nil, err
	}
	if off > 0 {
		// The first line is probably cut; drop it.
		if i := bytes.IndexByte(buf, '\n'); i >= 0 {
			buf = buf[i+1:]
		} else {
			return nil, nil
		}
	}
	return splitLines(buf), nil
}

// readHead returns the complete lines in the first n bytes of the file.
func readHead(path string, n int) ([][]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	buf := make([]byte, n)
	got, err := io.ReadFull(f, buf)
	if err != nil && err != io.ErrUnexpectedEOF && err != io.EOF {
		return nil, err
	}
	buf = buf[:got]
	if got == n {
		if i := bytes.LastIndexByte(buf, '\n'); i >= 0 {
			buf = buf[:i]
		}
	}
	return splitLines(buf), nil
}

func splitLines(buf []byte) [][]byte {
	var out [][]byte
	for _, l := range bytes.Split(buf, []byte{'\n'}) {
		if l = bytes.TrimSpace(l); len(l) > 0 {
			out = append(out, l)
		}
	}
	return out
}

// folderName is the last element of a working directory, for either path style.
func folderName(cwd string) string {
	cwd = strings.TrimRight(strings.TrimSpace(cwd), `\/`)
	if cwd == "" {
		return ""
	}
	return filepath.Base(strings.ReplaceAll(cwd, `\`, "/"))
}
