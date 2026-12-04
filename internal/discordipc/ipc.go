//go:build windows

package discordipc

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Microsoft/go-winio"
)

const (
	opHandshake = iota
	opFrame
	opClose
	opPing
	opPong

	ipcWriteTimeout = 2 * time.Second
	TypePlaying     = 0
	TypeStreaming   = 1
	TypeListening   = 2
	TypeWatching    = 3
)

type Timestamps struct {
	Start int64 `json:"start,omitempty"`
	End   int64 `json:"end,omitempty"`
}
type Assets struct {
	LargeImage string `json:"large_image,omitempty"`
	LargeText  string `json:"large_text,omitempty"`
	SmallImage string `json:"small_image,omitempty"`
	SmallText  string `json:"small_text,omitempty"`
}
type Button struct {
	Label string `json:"label"`
	URL   string `json:"url"`
}
type Activity struct {
	Name              string      `json:"name,omitempty"`
	Type              int         `json:"type,omitempty"`
	StatusDisplayType int         `json:"status_display_type,omitempty"`
	Details           string      `json:"details,omitempty"`
	State             string      `json:"state,omitempty"`
	Timestamps        *Timestamps `json:"timestamps,omitempty"`
	Assets            *Assets     `json:"assets,omitempty"`
	Buttons           []Button    `json:"buttons,omitempty"`
	Instance          bool        `json:"instance,omitempty"`
}

type frame struct {
	Op    int             `json:"-"`
	Body  []byte          `json:"-"`
	Args  json.RawMessage `json:"args,omitempty"`
	Cmd   string          `json:"cmd,omitempty"`
	Nonce string          `json:"nonce,omitempty"`
	Evt   *string         `json:"evt,omitempty"`
	Data  json.RawMessage `json:"data,omitempty"`
	Error json.RawMessage `json:"error,omitempty"`
	Code  int             `json:"code,omitempty"`
	Msg2  string          `json:"message,omitempty"`
}

type Transport interface{ io.ReadWriteCloser }
type deadlineSetter interface {
	SetReadDeadline(time.Time) error
	SetWriteDeadline(time.Time) error
}

func isTimeout(err error) bool {
	var ne net.Error
	return errors.Is(err, os.ErrDeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout())
}

func pipeName(index int) string { return fmt.Sprintf(`\\.\pipe\discord-ipc-%d`, index) }

func dialPipe(path string) (Transport, error) {
	timeout := 250 * time.Millisecond
	return winio.DialPipe(path, &timeout)
}

func Dial() (Transport, error) {
	var lastErr error
	for i := 0; i < 10; i++ {
		if f, err := dialPipe(pipeName(i)); err == nil {
			return f, nil
		} else {
			lastErr = err
		}
	}
	return nil, fmt.Errorf("discordipc: no discord pipe found (is Discord running?): %w", lastErr)
}

type Client struct {
	transport    Transport
	clientID     string
	mu, writeMu  sync.Mutex
	pending      map[string]chan *frame
	nonce        atomic.Int64
	readOnce     sync.Once
	accepted     *Activity
	acceptedData json.RawMessage
	closed       atomic.Bool
}

func NewClient(t Transport, clientID string) *Client {
	return &Client{transport: t, clientID: clientID, pending: map[string]chan *frame{}}
}

func Connect(clientID string) (*Client, error) {
	t, err := Dial()
	if err != nil {
		return nil, err
	}
	c := NewClient(t, clientID)
	if err := c.handshake(); err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

func (c *Client) writeRaw(op int, payload []byte) error {
	return c.writeRawTimeout(op, payload, ipcWriteTimeout)
}

func runTimed[T any](c *Client, timeout time.Duration, setDL func(time.Time) error, fn func() (T, error), label string) (T, error) {
	var z T
	if setDL != nil && setDL(time.Now().Add(timeout)) == nil {
		v, err := fn()
		_ = setDL(time.Time{})
		if isTimeout(err) {
			c.Close()
			return z, fmt.Errorf("%s timed out after %s", label, timeout)
		}
		return v, err
	}
	type res struct {
		v   T
		err error
	}
	done := make(chan res, 1)
	go func() { v, err := fn(); done <- res{v, err} }()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case r := <-done:
		return r.v, r.err
	case <-timer.C:
		c.Close()
		return z, fmt.Errorf("%s timed out after %s", label, timeout)
	}
}

func (c *Client) writeRawTimeout(op int, payload []byte, timeout time.Duration) error {
	packet := make([]byte, 8+len(payload))
	binary.LittleEndian.PutUint32(packet[0:4], uint32(op))
	binary.LittleEndian.PutUint32(packet[4:8], uint32(len(payload)))
	copy(packet[8:], payload)
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.closed.Load() {
		return errors.New("discordipc: client closed")
	}
	var setDL func(time.Time) error
	if ds, ok := c.transport.(deadlineSetter); ok {
		setDL = ds.SetWriteDeadline
	}
	n, err := runTimed(c, timeout, setDL, func() (int, error) { return c.transport.Write(packet) }, "discordipc: write")
	if err != nil {
		return err
	}
	if n != len(packet) {
		return io.ErrShortWrite
	}
	return nil
}

func (c *Client) handshake() error {
	hello, _ := json.Marshal(map[string]any{"v": 1, "client_id": c.clientID})
	if err := c.writeRaw(opHandshake, hello); err != nil {
		return fmt.Errorf("discordipc: handshake write: %w", err)
	}
	f, err := c.recvWithTimeout(5 * time.Second)
	if err != nil {
		return fmt.Errorf("discordipc: handshake read: %w", err)
	}
	if f.Evt == nil || *f.Evt != "READY" {
		return fmt.Errorf("discordipc: expected READY, got cmd=%q evt=%v", f.Cmd, f.Evt)
	}
	c.readOnce.Do(func() { go c.readLoop() })
	return nil
}

func (c *Client) request(f *frame, timeout time.Duration) (*frame, error) {
	nonce := strconv.FormatInt(c.nonce.Add(1), 10)
	f.Nonce = nonce
	payload, err := json.Marshal(f)
	if err != nil {
		return nil, err
	}
	ch := make(chan *frame, 1)
	c.mu.Lock()
	c.pending[nonce] = ch
	c.mu.Unlock()
	defer func() { c.mu.Lock(); delete(c.pending, nonce); c.mu.Unlock() }()
	if err := c.writeRaw(opFrame, payload); err != nil {
		return nil, err
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case resp := <-ch:
		if resp.Evt != nil && *resp.Evt == "ERROR" {
			var rpcErr struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
			}
			if len(resp.Data) > 0 && json.Unmarshal(resp.Data, &rpcErr) != nil {
				return nil, fmt.Errorf("discordipc: %s returned malformed error data", f.Cmd)
			}
			if rpcErr.Code == 0 {
				rpcErr.Code = resp.Code
			}
			if rpcErr.Message == "" {
				rpcErr.Message = resp.Msg2
			}
			if rpcErr.Message == "" {
				rpcErr.Message = "Discord rejected the command"
			}
			return nil, fmt.Errorf("discordipc: %s failed: code=%d %s", f.Cmd, rpcErr.Code, rpcErr.Message)
		}
		if resp.Code != 0 && len(resp.Data) == 0 {
			return nil, fmt.Errorf("discordipc: %s failed: code=%d %s", f.Cmd, resp.Code, resp.Msg2)
		}
		return resp, nil
	case <-timer.C:
		return nil, fmt.Errorf("discordipc: %s timed out", f.Cmd)
	}
}

func (c *Client) recvWithTimeout(timeout time.Duration) (*frame, error) {
	var setDL func(time.Time) error
	if ds, ok := c.transport.(deadlineSetter); ok {
		setDL = ds.SetReadDeadline
	}
	return runTimed(c, timeout, setDL, c.recv, "read")
}

func (c *Client) recv() (*frame, error) {
	var head [8]byte
	if _, err := io.ReadFull(c.transport, head[:]); err != nil {
		return nil, err
	}
	op, n := int(binary.LittleEndian.Uint32(head[0:])), binary.LittleEndian.Uint32(head[4:])
	if n > 1<<20 {
		return nil, fmt.Errorf("discordipc: frame too large: %d", n)
	}
	body := make([]byte, n)
	if n > 0 {
		if _, err := io.ReadFull(c.transport, body); err != nil {
			return nil, err
		}
	}
	f := &frame{Op: op, Body: body}
	if len(body) > 0 && json.Unmarshal(body, f) != nil {
		return nil, errors.New("discordipc: bad frame json")
	}
	return f, nil
}

func (c *Client) readLoop() {
	for {
		f, err := c.recv()
		if err != nil {
			if !c.closed.Load() {
				c.failPending("transport closed: " + err.Error())
				c.Close()
			}
			return
		}
		switch {
		case f.Op == opPing:
			if err := c.writeRaw(opPong, f.Body); err != nil {
				c.failPending("PING response failed: " + err.Error())
				c.Close()
				return
			}
		case f.Op == opClose:
			c.failPending("Discord closed the IPC connection")
			c.Close()
			return
		case f.Nonce != "":
			c.mu.Lock()
			ch, ok := c.pending[f.Nonce]
			c.mu.Unlock()
			if ok {
				select {
				case ch <- f:
				default:
				}
			}
		}
	}
}

func (c *Client) SetActivity(a *Activity) error {
	args, _ := json.Marshal(map[string]any{"pid": os.Getpid(), "activity": a})
	resp, err := c.request(&frame{Cmd: "SET_ACTIVITY", Args: args}, 5*time.Second)
	if err != nil {
		return err
	}
	if resp.Cmd != "SET_ACTIVITY" {
		return fmt.Errorf("discordipc: expected SET_ACTIVITY reply, got %q", resp.Cmd)
	}
	var accepted *Activity
	if a != nil && len(resp.Data) > 0 && json.Unmarshal(resp.Data, &accepted) != nil {
		accepted = nil
	}
	c.mu.Lock()
	c.accepted, c.acceptedData = accepted, append(json.RawMessage(nil), resp.Data...)
	c.mu.Unlock()
	return nil
}

func (c *Client) AcceptedActivity() *Activity {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.accepted == nil {
		return nil
	}
	a := *c.accepted
	if a.Assets != nil {
		assets := *a.Assets
		a.Assets = &assets
	}
	if a.Timestamps != nil {
		ts := *a.Timestamps
		a.Timestamps = &ts
	}
	a.Buttons = append([]Button(nil), a.Buttons...)
	return &a
}

func (c *Client) AcceptedPayload() json.RawMessage {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append(json.RawMessage(nil), c.acceptedData...)
}
func (c *Client) Ping() error { return c.writeRaw(opPing, []byte(`{"v":1}`)) }
func (c *Client) Alive() bool { return !c.closed.Load() }

func (c *Client) failPending(message string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for nonce, ch := range c.pending {
		select {
		case ch <- &frame{Cmd: "ERROR", Code: -1, Msg2: message}:
		default:
		}
		delete(c.pending, nonce)
	}
}

func (c *Client) Close() {
	if c.closed.CompareAndSwap(false, true) {
		if c.transport != nil {
			_ = c.transport.Close()
		}
		c.failPending("client closed")
	}
}
