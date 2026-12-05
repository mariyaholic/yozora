//go:build yozoradev

package detect

import (
	"encoding/json"
	"math"
	"path/filepath"
	"strings"
	"time"
)

// ---- Hermes: %LOCALAPPDATA%\hermes\state.db ----

// HermesSessions reads the Hermes state database at path, at most one session:
// the one that wrote last.
func HermesSessions(path string, now time.Time, window time.Duration) []Session {
	return oneDB(path, now, window, hermesSession)
}

func hermesSession(path string, mod time.Time) (Session, bool) {
	db, err := openDB(path)
	if err != nil {
		return Session{}, false
	}
	defer db.Close()
	var sid, role string
	var toolCalls, finish *string
	if db.QueryRow(`SELECT session_id, role, tool_calls, finish_reason FROM messages ORDER BY id DESC LIMIT 1`).Scan(&sid, &role, &toolCalls, &finish) != nil {
		return Session{}, false
	}
	s := Session{Tool: "Hermes", Updated: mod, FromLog: true, Doing: Thinking}
	if role == "assistant" {
		s.Doing = Waiting
		if name := lastCallName(deref(toolCalls)); name != "" {
			s.Doing = toolDoing(name)
		}
	}
	var source, model, cwd *string
	var started any
	if db.QueryRow(`SELECT source, model, cwd, started_at FROM sessions WHERE id = ?`, sid).Scan(&source, &model, &cwd, &started) == nil {
		s.Model = deref(model)
		s.Project = folderName(deref(cwd))
		s.Surface = surfaceName(deref(source))
		if s.Surface == "" {
			s.Surface = deref(source)
		}
		s.Started = unixAny(started)
	}
	return s, true
}

// lastCallName is the name of the last call in an OpenAI-style tool_calls list.
func lastCallName(raw string) string {
	var calls []struct {
		Name     string `json:"name"`
		Function struct {
			Name string `json:"name"`
		} `json:"function"`
	}
	if raw == "" || json.Unmarshal([]byte(raw), &calls) != nil || len(calls) == 0 {
		return ""
	}
	c := calls[len(calls)-1]
	return firstNonEmpty(c.Function.Name, c.Name)
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// unixAny reads a time stored as Unix seconds (integer or real) or milliseconds.
func unixAny(v any) time.Time {
	var f float64
	switch x := v.(type) {
	case int64:
		f = float64(x)
	case float64:
		f = x
	default:
		return time.Time{}
	}
	if f <= 0 {
		return time.Time{}
	}
	if f > 1e12 {
		return time.UnixMilli(int64(f))
	}
	sec, frac := math.Modf(f)
	return time.Unix(int64(sec), int64(frac*1e9))
}

// ---- Freebuff: ~/.config/freebuff-desktop/projects/*/desktop-v2.db ----

// FreebuffSessions reads the Freebuff project databases under root
// (~/.config/freebuff-desktop/projects).
func FreebuffSessions(root string, now time.Time, window time.Duration) []Session {
	var out []Session
	for _, f := range recentDBs([]string{filepath.Join(root, "*", "desktop-v2.db")}, now, window, 2) {
		if s, ok := cachedRead(freebuffSession, f.path, f.mod); ok {
			out = append(out, s)
		}
	}
	return out
}

func freebuffSession(path string, mod time.Time) (Session, bool) {
	db, err := openDB(path)
	if err != nil {
		return Session{}, false
	}
	defer db.Close()
	// The thread with the newest message, found through the messages primary
	// key: sorting threads by updated_at reads every thread's large snapshot columns.
	var id string
	if db.QueryRow(`SELECT thread_id FROM messages ORDER BY seq DESC LIMIT 1`).Scan(&id) != nil {
		return Session{}, false
	}
	var model, effort, turn, project *string
	var created any
	if db.QueryRow(`SELECT model, reasoning_effort, turn_state, project_path, created_at FROM threads WHERE id = ?`, id).
		Scan(&model, &effort, &turn, &project, &created) != nil {
		return Session{}, false
	}
	s := Session{Tool: "Freebuff", Surface: "desktop app", Model: deref(model), Effort: deref(effort),
		Project: folderName(deref(project)), Started: unixAny(created), Updated: mod, FromLog: true}
	if strings.Contains(strings.ToLower(deref(project)), `freebuff-desktop\cloud-projects`) ||
		strings.Contains(strings.ToLower(deref(project)), "freebuff-desktop/cloud-projects") {
		s.Project = "" // a cloud thread's folder is named by a hash, not by the project
	}
	if strings.EqualFold(deref(turn), "idle") {
		s.Doing = Waiting
		return s, true
	}
	s.Doing = Thinking
	var role string
	var parts *string
	if db.QueryRow(`SELECT role, parts_json FROM messages WHERE thread_id = ? ORDER BY seq DESC LIMIT 1`, id).Scan(&role, &parts) == nil && role == "assistant" {
		var ps []struct {
			Kind     string `json:"kind"`
			ToolName string `json:"toolName"`
		}
		if json.Unmarshal([]byte(deref(parts)), &ps) == nil && len(ps) > 0 {
			switch last := ps[len(ps)-1]; last.Kind {
			case "tool":
				s.Doing = toolDoing(last.ToolName)
			case "text":
				s.Doing = Writing
			}
		}
	}
	return s, true
}
