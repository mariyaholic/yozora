//go:build windows

package discordipc

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Microsoft/go-winio"
)

type mockDiscord struct {
	t                                io.ReadWriteCloser
	gotActivity                      chan Activity
	gotPong                          chan []byte
	rejectActivity, echoButtonLabels bool
}

func (m *mockDiscord) serve() {
	go func() {
		for {
			var head [8]byte
			if _, err := io.ReadFull(m.t, head[:]); err != nil {
				return
			}
			op, n := int(binary.LittleEndian.Uint32(head[0:])), binary.LittleEndian.Uint32(head[4:])
			body := make([]byte, n)
			if n > 0 {
				if _, err := io.ReadFull(m.t, body); err != nil {
					return
				}
			}
			switch op {
			case opHandshake:
				m.reply(opFrame, map[string]any{"cmd": "DISPATCH", "evt": "READY", "data": map[string]any{"v": 1}})
			case opFrame:
				var f frame
				_ = json.Unmarshal(body, &f)
				if f.Cmd != "SET_ACTIVITY" {
					continue
				}
				var args struct {
					Activity Activity `json:"activity"`
				}
				_ = json.Unmarshal(f.Args, &args)
				m.gotActivity <- args.Activity
				switch {
				case m.rejectActivity:
					m.reply(opFrame, map[string]any{"cmd": "SET_ACTIVITY", "evt": "ERROR", "nonce": f.Nonce, "data": map[string]any{"code": 4006, "message": "auth required"}})
				case m.echoButtonLabels:
					labels, urls := make([]string, len(args.Activity.Buttons)), make([]string, len(args.Activity.Buttons))
					for i, b := range args.Activity.Buttons {
						labels[i], urls[i] = b.Label, b.URL
					}
					m.reply(opFrame, map[string]any{"cmd": "SET_ACTIVITY", "nonce": f.Nonce, "data": map[string]any{"name": args.Activity.Name, "details": args.Activity.Details, "buttons": labels, "metadata": map[string]any{"button_urls": urls}}})
				default:
					m.reply(opFrame, map[string]any{"cmd": "SET_ACTIVITY", "nonce": f.Nonce, "data": args.Activity})
				}
			case opPing:
				m.reply(opPong, map[string]any{"v": 1})
			case opPong:
				if m.gotPong != nil {
					m.gotPong <- append([]byte(nil), body...)
				}
			}
		}
	}()
}

func (m *mockDiscord) reply(op int, v any) { b, _ := json.Marshal(v); m.replyRaw(op, b) }
func (m *mockDiscord) replyRaw(op int, b []byte) {
	pkt := make([]byte, 8+len(b))
	binary.LittleEndian.PutUint32(pkt[0:4], uint32(op))
	binary.LittleEndian.PutUint32(pkt[4:8], uint32(len(b)))
	copy(pkt[8:], b)
	_, _ = m.t.Write(pkt)
}

type testTransport struct {
	mu                    sync.Mutex
	closedCh              chan struct{}
	once                  sync.Once
	writes                int
	data                  bytes.Buffer
	writeDeadline, closed bool
	writeErr              error
	blocking              bool
}

func (t *testTransport) Read([]byte) (int, error) {
	if t.blocking {
		<-t.closedCh
		return 0, io.EOF
	}
	if t.writeErr != nil {
		return 0, os.ErrDeadlineExceeded
	}
	return 0, io.EOF
}
func (t *testTransport) Write(p []byte) (int, error) {
	if t.blocking {
		<-t.closedCh
		return 0, io.ErrClosedPipe
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.writeErr != nil {
		return 0, t.writeErr
	}
	t.writes++
	return t.data.Write(p)
}
func (t *testTransport) Close() error {
	t.mu.Lock()
	t.closed = true
	t.mu.Unlock()
	if t.closedCh != nil {
		t.once.Do(func() { close(t.closedCh) })
	}
	return nil
}
func (t *testTransport) SetReadDeadline(time.Time) error { return nil }
func (t *testTransport) SetWriteDeadline(time.Time) error {
	if t.blocking {
		return errors.New("unsupported")
	}
	t.mu.Lock()
	t.writeDeadline = true
	t.mu.Unlock()
	return nil
}

func TestIPCClientHandshakeActivityPingReadbackAndErrors(t *testing.T) {
	tr := &testTransport{}
	c0 := NewClient(tr, "42")
	defer c0.Close()
	if err := c0.writeRaw(opFrame, []byte(`{"x":1}`)); err != nil || tr.writes != 1 {
		t.Fatalf("writeRaw writes=%d err=%v", tr.writes, err)
	}
	a, b := net.Pipe()
	pongCh := make(chan []byte, 1)
	m := &mockDiscord{t: a, gotActivity: make(chan Activity, 4), gotPong: pongCh}
	m.serve()
	c := NewClient(b, "123456789012345678")
	defer c.Close()
	if err := c.handshake(); err != nil {
		t.Fatal(err)
	}
	m.replyRaw(opPing, []byte(`{"marker":"p"}`))
	if got := <-pongCh; !bytes.Equal(got, []byte(`{"marker":"p"}`)) {
		t.Fatalf("pong=%s", got)
	}
	act := &Activity{Name: "Yozora", Type: TypeListening, Details: "Way Back", Buttons: []Button{{Label: "Listen", URL: "https://example.test"}}}
	if err := c.SetActivity(act); err != nil || c.AcceptedActivity().Details != "Way Back" || (<-m.gotActivity).Details != "Way Back" || c.SetActivity(nil) != nil || c.Ping() != nil {
		t.Fatal("SetActivity/clear/ping failed")
	}
	_ = a.Close()
	for dl := time.Now().Add(time.Second); c.Alive() && time.Now().Before(dl); {
		time.Sleep(5 * time.Millisecond)
	}
	if c.Alive() {
		t.Fatal("remained alive after transport close")
	}
	for _, reject := range []bool{false, true} {
		a2, b2 := net.Pipe()
		(&mockDiscord{t: a2, gotActivity: make(chan Activity, 1), echoButtonLabels: !reject, rejectActivity: reject}).serve()
		c2 := NewClient(b2, "42")
		_ = c2.handshake()
		err := c2.SetActivity(&Activity{Name: "Spotify", Details: "track", Buttons: []Button{{Label: "L", URL: "https://x"}}})
		if reject && (err == nil || !strings.Contains(err.Error(), "4006")) {
			t.Fatalf("expected 4006 error, got %v", err)
		}
		if !reject && (err != nil || !json.Valid(c2.AcceptedPayload())) {
			t.Fatalf("label-only readback failed: %v", err)
		}
		c2.Close()
	}
}

func TestIPCTimeoutDeadlinesAndNamedPipe(t *testing.T) {
	c := NewClient(&testTransport{blocking: true, closedCh: make(chan struct{})}, "42")
	if err := c.writeRawTimeout(opFrame, []byte(`{}`), 10*time.Millisecond); err == nil || !strings.Contains(err.Error(), "write timed out") || c.Alive() {
		t.Fatalf("blocking timeout failed: %v alive=%v", err, c.Alive())
	}
	dt := &testTransport{writeErr: os.ErrDeadlineExceeded}
	if err := NewClient(dt, "42").writeRawTimeout(opFrame, []byte(`{}`), 50*time.Millisecond); err == nil || !dt.writeDeadline || !dt.closed {
		t.Fatalf("deadline transport failed: %v", err)
	}
	sentinel := errors.New("pipe gone")
	cd2 := NewClient(&testTransport{writeErr: sentinel}, "42")
	defer cd2.Close()
	if err := cd2.writeRawTimeout(opFrame, []byte(`{}`), 50*time.Millisecond); !errors.Is(err, sentinel) || !cd2.Alive() {
		t.Fatalf("non-timeout closed client: %v", err)
	}
	path := fmt.Sprintf(`\\.\pipe\yozora-test-%d-%d`, os.Getpid(), time.Now().UnixNano())
	ln, err := winio.ListenPipe(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		if conn, err := ln.Accept(); err == nil {
			(&mockDiscord{t: conn, gotActivity: make(chan Activity, 2)}).serve()
			t.Cleanup(func() { _ = conn.Close() })
		}
	}()
	var tr Transport
	for dl := time.Now().Add(time.Second); tr == nil && time.Now().Before(dl); {
		if tr, err = dialPipe(path); err != nil {
			time.Sleep(5 * time.Millisecond)
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	cp := NewClient(tr, "42")
	defer cp.Close()
	if err := cp.handshake(); err != nil || cp.SetActivity(&Activity{Details: "pipe track"}) != nil {
		t.Fatal("named pipe IPC failed")
	}
}
