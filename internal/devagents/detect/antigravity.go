//go:build yozoradev

package detect

import (
	"database/sql"
	"path/filepath"
	"regexp"
	"sync"
	"time"
)

// Antigravity keeps one SQLite database per conversation, under
// ~/.gemini/antigravity/conversations for the app and
// ~/.gemini/antigravity-cli/conversations for the agy CLI. Each step is a
// row whose payload is a protobuf message. The field numbers below were read
// from local databases; Antigravity does not publish them.
const (
	agStepUser    = 14  // the user's message
	agStepReply   = 15  // a model response
	agStepTool    = 132 // a tool call; its name is at payload 5.4.2
	agRunning     = 2   // status of a step still in progress
	agPending     = 1   // status of a tool call not yet started
	agGenModelFld = 19  // gen_metadata.data field 1.19 is the model id
)

var (
	fileURI = regexp.MustCompile(`file:///[^\x00-\x1f"]+`)
	// A thinking tier is part of the model id, for example gemini-4-hydrogen-tiered-high.
	tieredModel = regexp.MustCompile(`^(.+)-tiered-([a-z]+)$`)
)

// AntigravitySessions reads the conversation databases under root
// (~/.gemini). App conversations show as the AI IDE, agy ones as the CLI.
func AntigravitySessions(root string, now time.Time, window time.Duration) []Session {
	var out []Session
	for _, src := range []struct{ dir, surface string }{{"antigravity", "AI IDE"}, {"antigravity-cli", "CLI"}} {
		for _, f := range recentDBs([]string{filepath.Join(root, src.dir, "conversations", "*.db")}, now, window, 2) {
			if s, ok := cachedRead(antigravitySession, f.path, f.mod); ok {
				s.Surface = src.surface
				out = append(out, s)
			}
		}
	}
	return out
}

func antigravitySession(path string, mod time.Time) (Session, bool) {
	db, err := openDB(path)
	if err != nil {
		return Session{}, false
	}
	defer db.Close()
	s := Session{Tool: "Antigravity", Updated: mod, FromLog: true}
	// steps has no index on idx; rows are inserted in idx order, so rowid
	// gives the newest steps without sorting the table.
	// Payloads reach hundreds of kilobytes, so they are read only for the one
	// step whose tool name is needed.
	rows, err := db.Query(`SELECT rowid, step_type, status FROM steps ORDER BY rowid DESC LIMIT 40`)
	if err != nil {
		return Session{}, false
	}
	var toolRow int64 = -1
	for rows.Next() && s.Doing == Unknown {
		var rowid int64
		var typ, status int
		if rows.Scan(&rowid, &typ, &status) != nil {
			continue
		}
		s.Doing = antigravityDoing(typ, status)
		if s.Doing == Tools {
			toolRow = rowid
		}
	}
	rows.Close()
	if s.Doing == Unknown {
		return Session{}, false
	}
	if toolRow >= 0 {
		var payload []byte
		if db.QueryRow(`SELECT step_payload FROM steps WHERE rowid = ?`, toolRow).Scan(&payload) == nil {
			s.Doing = toolDoing(pbString(payload, 5, 4, 2))
		}
	}
	s.Model, s.Effort = antigravityModel(db, path)
	var meta []byte
	if db.QueryRow(`SELECT data FROM trajectory_metadata_blob LIMIT 1`).Scan(&meta) == nil {
		if m := fileURI.Find(meta); m != nil {
			s.Project = fileURIFolder(string(m))
		}
	}
	var first []byte
	if db.QueryRow(`SELECT metadata FROM steps ORDER BY rowid LIMIT 1`).Scan(&first) == nil {
		// metadata field 1 is a timestamp {1: seconds, 2: nanos}.
		if ts, ok := pbBytes(first, 1); ok {
			pbFields(ts, func(n, wire int, _ []byte, v uint64) bool {
				if n == 1 && wire == 0 {
					s.Started = time.Unix(int64(v), 0)
					return false
				}
				return true
			})
		}
	}
	return s, true
}

// antigravityDoing reads a step's type and status. A running tool call gives
// Tools, which the caller refines with the tool's name.
func antigravityDoing(typ, status int) Doing {
	busy := status == agRunning || status == agPending
	switch typ {
	case agStepUser:
		return Thinking
	case agStepReply:
		if busy {
			return Writing
		}
		return Waiting
	case agStepTool:
		if busy {
			return Tools
		}
		return Thinking
	}
	return Unknown // system and bookkeeping steps say nothing about the turn
}

// agModels remembers each conversation's model by its newest generation
// record, since a record is over a megabyte and the model rarely changes.
var agModels = struct {
	sync.Mutex
	m map[string]agModel
}{m: map[string]agModel{}}

type agModel struct {
	idx           int64
	model, effort string
}

func antigravityModel(db *sql.DB, path string) (model, effort string) {
	var idx int64
	if db.QueryRow(`SELECT idx FROM gen_metadata ORDER BY idx DESC LIMIT 1`).Scan(&idx) != nil {
		return "", ""
	}
	agModels.Lock()
	c, ok := agModels.m[path]
	agModels.Unlock()
	if ok && c.idx == idx {
		return c.model, c.effort
	}
	var gen []byte
	if db.QueryRow(`SELECT data FROM gen_metadata WHERE idx = ?`, idx).Scan(&gen) != nil {
		return "", ""
	}
	c = agModel{idx: idx, model: pbString(gen, 1, agGenModelFld)}
	if m := tieredModel.FindStringSubmatch(c.model); m != nil {
		c.model, c.effort = m[1], m[2]
	}
	agModels.Lock()
	if len(agModels.m) > 64 {
		clear(agModels.m)
	}
	agModels.m[path] = c
	agModels.Unlock()
	return c.model, c.effort
}
