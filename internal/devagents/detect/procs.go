//go:build yozoradev

package detect

import (
	"path/filepath"
	"strings"
	"time"
)

// App is one row of the process table: an executable name and what it is.
type App struct {
	Exe     string `toml:"exe"`     // file name, case-insensitive, for example "Cursor.exe"
	Tool    string `toml:"tool"`    // name shown on the card
	Surface string `toml:"surface"` // for example "AI IDE", "desktop app", "CLI"
	// PathHas, when set, must appear in the executable's full path (case-insensitive).
	PathHas string `toml:"path_has"`
}

// DefaultApps are the tools detected by process when no log says more.
// Earlier rows win when several are running.
var DefaultApps = []App{
	{Exe: "Cursor.exe", Tool: "Cursor", Surface: "AI IDE"},
	{Exe: "Windsurf.exe", Tool: "Windsurf", Surface: "AI IDE"},
	{Exe: "Antigravity.exe", Tool: "Antigravity", Surface: "AI IDE"},
	{Exe: "Kiro.exe", Tool: "Kiro", Surface: "AI IDE"},
	{Exe: "Trae.exe", Tool: "Trae", Surface: "AI IDE"},
	{Exe: "claude.exe", Tool: "Claude Code", Surface: "CLI", PathHas: `\.local\bin\`},
	{Exe: "codex.exe", Tool: "Codex", Surface: "CLI"},
	{Exe: "opencode.exe", Tool: "opencode", Surface: "CLI"},
	{Exe: "dsh.exe", Tool: "dsh", Surface: "CLI"},
	{Exe: "mimo.exe", Tool: "MiMo Code", Surface: "CLI"},
	{Exe: "hermes.exe", Tool: "Hermes", Surface: "CLI"},
	{Exe: "agy.exe", Tool: "Antigravity", Surface: "CLI"},
	{Exe: "aider.exe", Tool: "Aider", Surface: "CLI"},
	{Exe: "claude.exe", Tool: "Claude", Surface: "desktop app"},
	{Exe: "ChatGPT.exe", Tool: "ChatGPT", Surface: "desktop app"},
	{Exe: "Command Code.exe", Tool: "Command Code", Surface: "desktop app"},
	{Exe: "Freebuff.exe", Tool: "Freebuff", Surface: "desktop app"},
}

// Process is a running executable: its file name and, when readable, its full path.
type Process struct {
	Exe  string
	Path string
}

// ProcessSessions matches running processes against the table, in table order,
// one session per tool.
func ProcessSessions(procs []Process, apps []App, now time.Time) []Session {
	var out []Session
	seen := map[string]bool{}
	for _, a := range apps {
		if seen[a.Tool+"\x00"+a.Surface] {
			continue
		}
		for _, p := range procs {
			if !strings.EqualFold(p.Exe, a.Exe) && !strings.EqualFold(filepath.Base(p.Path), a.Exe) {
				continue
			}
			if a.PathHas != "" && !strings.Contains(strings.ToLower(p.Path), strings.ToLower(a.PathHas)) {
				continue
			}
			seen[a.Tool+"\x00"+a.Surface] = true
			// The same executable never matches two rows: a CLI claude.exe is not also the desktop app.
			procs = without(procs, p)
			out = append(out, Session{Tool: a.Tool, Surface: a.Surface, Doing: Open, Updated: now})
			break
		}
	}
	return out
}

func without(procs []Process, drop Process) []Process {
	out := make([]Process, 0, len(procs))
	for _, p := range procs {
		if !strings.EqualFold(p.Exe, drop.Exe) || p.Path != drop.Path {
			out = append(out, p)
		}
	}
	return out
}
