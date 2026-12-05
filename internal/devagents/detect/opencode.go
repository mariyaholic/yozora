//go:build yozoradev

package detect

import (
	"database/sql"
	"encoding/json"
	"time"
)

// opencode and its fork MiMo Code keep sessions in one SQLite database
// (~/.local/share/opencode/opencode.db, ~/.local/share/mimocode/mimocode.db).
// Newer opencode writes session_message rows; MiMo Code and older opencode
// write message and part rows. Both are read with indexed queries only.

// OpencodeSessions reads the database at path for the named tool, at most one
// session: the one that wrote last.
func OpencodeSessions(path, tool string, now time.Time, window time.Duration) []Session {
	return oneDB(path, now, window, func(path string, mod time.Time) (Session, bool) {
		return opencodeSession(path, tool, mod)
	})
}

// oneDB reads a tool's single database through the memo, when the database
// changed within window of now.
func oneDB(path string, now time.Time, window time.Duration, read func(string, time.Time) (Session, bool)) []Session {
	mod, ok := dbModTime(path)
	if !ok || now.Sub(mod) > window {
		return nil
	}
	if s, ok := cachedRead(read, path, mod); ok {
		return []Session{s}
	}
	return nil
}

func opencodeSession(path, tool string, mod time.Time) (Session, bool) {
	db, err := openDB(path)
	if err != nil {
		return Session{}, false
	}
	defer db.Close()
	s := Session{Tool: tool, Surface: "CLI", Updated: mod, FromLog: true}
	var sessionID string
	var ok bool
	if hasRows(db, "session_message") {
		sessionID, ok = opencodeV2(db, &s)
	} else {
		sessionID, ok = opencodeLegacy(db, &s)
	}
	if !ok || s.Doing == Unknown {
		return Session{}, false
	}
	for _, table := range []string{"session_v2", "session"} {
		var dir string
		var created int64
		if db.QueryRow(`SELECT directory, time_created FROM `+table+` WHERE id = ?`, sessionID).Scan(&dir, &created) == nil {
			if s.Project == "" {
				s.Project = folderName(dir)
			}
			s.Started = fromMillis(created)
			break
		}
	}
	return s, true
}

func hasRows(db *sql.DB, table string) bool {
	var one int
	return db.QueryRow(`SELECT 1 FROM `+table+` LIMIT 1`).Scan(&one) == nil
}

type opencodeTool struct {
	Type  string `json:"type"`
	Name  string `json:"name"` // session_message content
	Tool  string `json:"tool"` // part rows
	State *struct {
		Status string `json:"status"`
	} `json:"state"`
}

func (t opencodeTool) running() bool {
	return t.State != nil && (t.State.Status == "running" || t.State.Status == "pending")
}

// opencodeTurn says what an assistant message shows: last is its last content
// block, done whether the message is complete, finish why it ended.
func opencodeTurn(last *opencodeTool, done bool, finish string) Doing {
	switch {
	case last != nil && last.Type == "tool" && last.running():
		return toolDoing(firstNonEmpty(last.Name, last.Tool))
	case done && finish != "" && finish != "tool-calls" && finish != "tool_calls":
		return Waiting
	case done:
		return Thinking
	case last != nil && last.Type == "text":
		return Writing
	}
	return Thinking
}

func opencodeV2(db *sql.DB, s *Session) (string, bool) {
	rows, err := db.Query(`SELECT session_id, type, data FROM session_message ORDER BY rowid DESC LIMIT 20`)
	if err != nil {
		return "", false
	}
	defer rows.Close()
	var sessionID string
	for rows.Next() {
		var sid, typ string
		var data []byte
		if rows.Scan(&sid, &typ, &data) != nil {
			continue
		}
		if sessionID == "" {
			sessionID = sid
		} else if sid != sessionID {
			continue
		}
		var m struct {
			Time struct {
				Completed int64 `json:"completed"`
			} `json:"time"`
			Finish string `json:"finish"`
			Model  struct {
				ID      string `json:"id"`
				Variant string `json:"variant"`
			} `json:"model"`
			Content []opencodeTool `json:"content"`
		}
		if typ == "assistant" && json.Unmarshal(data, &m) == nil {
			if s.Model == "" {
				s.Model, s.Effort = m.Model.ID, m.Model.Variant
			}
			if s.Doing == Unknown {
				var last *opencodeTool
				if n := len(m.Content); n > 0 {
					last = &m.Content[n-1]
				}
				s.Doing = opencodeTurn(last, m.Time.Completed > 0, m.Finish)
			}
		}
		if s.Doing == Unknown {
			switch typ {
			case "idle":
				s.Doing = Waiting
			case "user":
				s.Doing = Thinking
			}
		}
		if s.Doing != Unknown && s.Model != "" {
			break
		}
	}
	return sessionID, sessionID != ""
}

func opencodeLegacy(db *sql.DB, s *Session) (string, bool) {
	rows, err := db.Query(`SELECT id, session_id, data FROM message ORDER BY rowid DESC LIMIT 20`)
	if err != nil {
		return "", false
	}
	type msg struct {
		id   string
		data []byte
	}
	var sessionID string
	var msgs []msg
	for rows.Next() {
		var id, sid string
		var data []byte
		if rows.Scan(&id, &sid, &data) != nil {
			continue
		}
		if sessionID == "" {
			sessionID = sid
		}
		if sid == sessionID {
			msgs = append(msgs, msg{id, data})
		}
	}
	rows.Close()
	for i, mm := range msgs {
		var m struct {
			Role    string `json:"role"`
			ModelID string `json:"modelID"`
			Variant string `json:"variant"`
			Finish  string `json:"finish"`
			Path    struct {
				Cwd string `json:"cwd"`
			} `json:"path"`
			Time struct {
				Completed int64 `json:"completed"`
			} `json:"time"`
		}
		if json.Unmarshal(mm.data, &m) != nil {
			continue
		}
		if s.Project == "" && m.Path.Cwd != "" {
			s.Project = folderName(m.Path.Cwd)
		}
		if m.Role == "assistant" && s.Model == "" {
			s.Model, s.Effort = m.ModelID, m.Variant
		}
		if i == 0 {
			if m.Role == "assistant" {
				s.Doing = opencodeTurn(lastPart(db, mm.id), m.Time.Completed > 0, m.Finish)
			} else {
				s.Doing = Thinking
			}
		}
		if s.Model != "" && s.Project != "" {
			break
		}
	}
	return sessionID, sessionID != ""
}

// lastPart is the last content part of a message, skipping step markers.
func lastPart(db *sql.DB, messageID string) *opencodeTool {
	rows, err := db.Query(`SELECT data FROM part WHERE message_id = ? ORDER BY id DESC LIMIT 8`, messageID)
	if err != nil {
		return nil
	}
	defer rows.Close()
	for rows.Next() {
		var data []byte
		var p opencodeTool
		if rows.Scan(&data) != nil || json.Unmarshal(data, &p) != nil {
			continue
		}
		switch p.Type {
		case "step-start", "step-finish", "snapshot", "patch":
			continue
		}
		return &p
	}
	return nil
}
