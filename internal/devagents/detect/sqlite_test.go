//go:build yozoradev

package detect

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// pb builds protobuf bytes for fixtures: pbS for a string or message field,
// pbV for a varint field.
func pbV(num int, v uint64) []byte { return append(pbKey(num, 0), pbUvarint(v)...) }
func pbS(num int, b []byte) []byte {
	return append(append(pbKey(num, 2), pbUvarint(uint64(len(b)))...), b...)
}
func pbKey(num, wire int) []byte { return pbUvarint(uint64(num<<3 | wire)) }
func pbUvarint(v uint64) []byte {
	var out []byte
	for v >= 0x80 {
		out = append(out, byte(v)|0x80)
		v >>= 7
	}
	return append(out, byte(v))
}
func cat(parts ...[]byte) []byte {
	var out []byte
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

func makeDB(t *testing.T, path string, stmts ...string) *sql.DB {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	return db
}

func exec(t *testing.T, db *sql.DB, q string, args ...any) {
	t.Helper()
	if _, err := db.Exec(q, args...); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

func TestPbBytes(t *testing.T) {
	msg := cat(pbV(1, 7), pbS(5, cat(pbV(1, 1), pbS(4, cat(pbS(1, []byte("id")), pbS(2, []byte("run_command")))))))
	if got := pbString(msg, 5, 4, 2); got != "run_command" {
		t.Fatalf("got %q", got)
	}
	if _, ok := pbBytes(msg, 9); ok {
		t.Fatal("found a missing field")
	}
	if _, ok := pbBytes([]byte{0x0a, 0x50, 0x01}, 1); ok {
		t.Fatal("read past the end of a truncated field")
	}
}

func TestAntigravitySessionStates(t *testing.T) {
	tool := func(name string) []byte { return pbS(5, pbS(4, pbS(2, []byte(name)))) }
	cases := []struct {
		name  string
		steps [][3]any // step_type, status, payload
		want  Doing
	}{
		{"user", [][3]any{{14, 3, []byte{}}}, Thinking},
		{"running command", [][3]any{{14, 3, []byte{}}, {15, 3, []byte{}}, {132, 2, tool("run_command")}}, Running},
		{"tool done means thinking", [][3]any{{14, 3, []byte{}}, {132, 3, tool("edit_file")}}, Thinking},
		{"reply ends the turn, bookkeeping skipped", [][3]any{{14, 3, []byte{}}, {132, 3, tool("view_file")}, {15, 3, []byte{}}, {101, 3, []byte{}}}, Waiting},
		{"streaming reply", [][3]any{{14, 3, []byte{}}, {15, 2, []byte{}}}, Writing},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			db := makeDB(t, filepath.Join(root, "antigravity", "conversations", "c.db"),
				"CREATE TABLE steps (idx integer, step_type integer, status integer, metadata blob, step_payload blob)",
				"CREATE TABLE gen_metadata (idx integer, data blob)",
				"CREATE TABLE trajectory_metadata_blob (id text, data blob)")
			for i, st := range c.steps {
				meta := pbS(1, cat(pbV(1, uint64(1795617565+i)), pbV(2, 5)))
				exec(t, db, "INSERT INTO steps VALUES (?, ?, ?, ?, ?)", i, st[0], st[1], meta, st[2])
			}
			exec(t, db, "INSERT INTO gen_metadata VALUES (0, ?)", pbS(1, pbS(19, []byte("gemini-old"))))
			exec(t, db, "INSERT INTO gen_metadata VALUES (1, ?)", pbS(1, cat(pbV(3, 9), pbS(19, []byte("gemini-4-hydrogen-tiered-high")))))
			exec(t, db, "INSERT INTO trajectory_metadata_blob VALUES ('main', ?)", pbS(2, []byte("file:///c%3A/Users/me/Desktop/Uika")))
			db.Close()
			got := AntigravitySessions(root, time.Now(), 15*time.Minute)
			if len(got) != 1 {
				t.Fatalf("sessions = %+v", got)
			}
			s := got[0]
			if s.Doing != c.want || s.Tool != "Antigravity" || s.Surface != "AI IDE" || s.Model != "gemini-4-hydrogen" || s.Effort != "high" || s.Project != "Uika" || !s.Started.Equal(time.Unix(1795617565, 0)) {
				t.Fatalf("session = %+v, want %v", s, c.want)
			}
		})
	}
}

func TestOpencodeV2(t *testing.T) {
	cases := []struct {
		name string
		rows [][2]string // type, data
		want Doing
	}{
		{"user", [][2]string{{"user", `{}`}}, Thinking},
		{"edit running", [][2]string{{"user", `{}`}, {"assistant", `{"time":{"created":1},"model":{"id":"hy4-flash-free","variant":"high"},"content":[{"type":"text","text":"x"},{"type":"tool","name":"edit","state":{"status":"running"}}]}`}}, Editing},
		{"tool calls done", [][2]string{{"assistant", `{"time":{"created":1,"completed":2},"finish":"tool-calls","model":{"id":"hy4-flash-free","variant":"high"},"content":[{"type":"tool","name":"bash","state":{"status":"completed"}}]}`}}, Thinking},
		{"idle", [][2]string{{"assistant", `{"time":{"completed":2},"finish":"stop","model":{"id":"hy4-flash-free","variant":"high"},"content":[{"type":"text","text":"x"}]}`}, {"idle", `{"outcome":"succeeded"}`}}, Waiting},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "opencode.db")
			db := makeDB(t, path,
				"CREATE TABLE session_message (id text primary key, session_id text, type text, seq integer, time_created integer, time_updated integer, data text)",
				"CREATE TABLE session_v2 (id text primary key, directory text, time_created integer)",
				"CREATE TABLE message (id text primary key, session_id text, data text)")
			exec(t, db, "INSERT INTO session_v2 VALUES ('ses_1', 'C:\\Users\\me\\Desktop\\Uika', 1790000000000)")
			// An older session's model must not leak into the newer one.
			exec(t, db, `INSERT INTO session_message VALUES ('m0', 'ses_0', 'assistant', 0, 0, 0, '{"model":{"id":"other"}}')`)
			for i, r := range c.rows {
				exec(t, db, "INSERT INTO session_message VALUES (?, 'ses_1', ?, ?, 0, 0, ?)", "m"+string(rune('a'+i)), r[0], i+1, r[1])
			}
			db.Close()
			got := OpencodeSessions(path, "opencode", time.Now(), 15*time.Minute)
			if len(got) != 1 {
				t.Fatalf("sessions = %+v", got)
			}
			s := got[0]
			if s.Doing != c.want || s.Tool != "opencode" || s.Project != "Uika" || s.Started.IsZero() {
				t.Fatalf("session = %+v, want %v", s, c.want)
			}
			if c.name != "user" && (s.Model != "hy4-flash-free" || s.Effort != "high") {
				t.Fatalf("model = %q %q", s.Model, s.Effort)
			}
		})
	}
}

func TestOpencodeLegacyMiMo(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mimocode.db")
	db := makeDB(t, path,
		"CREATE TABLE message (id text primary key, session_id text, data text)",
		"CREATE TABLE part (id text primary key, message_id text, data text)",
		"CREATE TABLE session (id text primary key, directory text, time_created integer)")
	exec(t, db, "INSERT INTO session VALUES ('s', 'D:\\work\\Argonaut_Oak', 1790000000000)")
	exec(t, db, `INSERT INTO message VALUES ('m1', 's', '{"role":"user"}')`)
	exec(t, db, `INSERT INTO message VALUES ('m2', 's', '{"role":"assistant","modelID":"mimo-v2.6","path":{"cwd":"D:\\work\\Argonaut_Oak"},"time":{"created":1}}')`)
	exec(t, db, `INSERT INTO part VALUES ('p1', 'm2', '{"type":"step-start"}')`)
	exec(t, db, `INSERT INTO part VALUES ('p2', 'm2', '{"type":"tool","tool":"bash","state":{"status":"running"}}')`)
	exec(t, db, `INSERT INTO part VALUES ('p3', 'm2', '{"type":"step-finish"}')`)
	db.Close()
	got := OpencodeSessions(path, "MiMo Code", time.Now(), 15*time.Minute)
	if len(got) != 1 || got[0].Doing != Running || got[0].Model != "mimo-v2.6" || got[0].Project != "Argonaut_Oak" || got[0].Tool != "MiMo Code" {
		t.Fatalf("sessions = %+v", got)
	}
	if got := OpencodeSessions(filepath.Join(t.TempDir(), "absent.db"), "opencode", time.Now(), time.Minute); got != nil {
		t.Fatalf("absent db gave %+v", got)
	}
}

func TestHermes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	db := makeDB(t, path,
		"CREATE TABLE sessions (id text primary key, source text, model text, cwd text, started_at real)",
		"CREATE TABLE messages (id integer primary key autoincrement, session_id text, role text, content text, tool_calls text, finish_reason text)")
	exec(t, db, "INSERT INTO sessions VALUES ('s', 'desktop', 'gpt-6-luna', 'C:\\Users\\me\\Desktop\\Uika', 1791172800.5)")
	exec(t, db, "INSERT INTO messages (session_id, role, content) VALUES ('s', 'user', 'secret')")
	exec(t, db, `INSERT INTO messages (session_id, role, tool_calls) VALUES ('s', 'assistant', '[{"id":"1","type":"function","function":{"name":"terminal","arguments":"secret"}}]')`)
	db.Close()
	got := HermesSessions(path, time.Now(), 15*time.Minute)
	if len(got) != 1 {
		t.Fatalf("sessions = %+v", got)
	}
	if s := got[0]; s.Doing != Running || s.Model != "gpt-6-luna" || s.Surface != "desktop app" || s.Project != "Uika" || s.Started.Unix() != 1791172800 {
		t.Fatalf("session = %+v", s)
	}
}

func TestFreebuff(t *testing.T) {
	root := t.TempDir()
	db := makeDB(t, filepath.Join(root, "p1", "desktop-v2.db"),
		"CREATE TABLE threads (id text primary key, model text, reasoning_effort text, turn_state text, project_path text, created_at integer, updated_at integer)",
		"CREATE TABLE messages (seq integer primary key autoincrement, thread_id text, role text, parts_json text)")
	exec(t, db, "INSERT INTO threads VALUES ('t', 'fbc/beam-free', 'high', 'running', 'D:\\work\\Argonaut_Oak', 1794485782671, 1794496865522)")
	exec(t, db, "INSERT INTO threads VALUES ('old', 'other', '', 'idle', 'D:\\x', 1, 2)")
	exec(t, db, `INSERT INTO messages (thread_id, role, parts_json) VALUES ('old', 'assistant', '[]')`)
	exec(t, db, `INSERT INTO messages (thread_id, role, parts_json) VALUES ('t', 'assistant', '[{"kind":"reasoning","text":"x"},{"kind":"tool","toolName":"str_replace","input":{}}]')`)
	db.Close()
	got := FreebuffSessions(root, time.Now(), 15*time.Minute)
	if len(got) != 1 {
		t.Fatalf("sessions = %+v", got)
	}
	if s := got[0]; s.Doing != Editing || s.Model != "fbc/beam-free" || s.Effort != "high" || s.Project != "Argonaut_Oak" || s.Started.IsZero() {
		t.Fatalf("session = %+v", s)
	}
}

func TestRememberReadsOnlyChangedFiles(t *testing.T) {
	calls := 0
	read := func() (Session, bool) { calls++; return Session{Tool: "x"}, true }
	t0 := time.Unix(1, 0)
	remember("memo-test", t0, read)
	remember("memo-test", t0, read)
	if s, ok := remember("memo-test", t0.Add(time.Second), read); !ok || s.Tool != "x" || calls != 2 {
		t.Fatalf("calls = %d", calls)
	}
}
