//go:build yozoradev

// Package detect finds AI coding tools in use: from the session logs some tools
// write, and from running processes for the rest.
package detect

import "time"

// Doing is what an agent is doing, as far as its log shows.
type Doing int

const (
	Unknown Doing = iota
	Thinking
	Writing
	Editing
	Running
	Reading
	Searching
	Delegating
	Tools
	Waiting
	Open // only a process is seen
)

var doingText = map[Doing]string{
	Thinking:   "Thinking",
	Writing:    "Writing a reply",
	Editing:    "Editing files",
	Running:    "Running a command",
	Reading:    "Reading code",
	Searching:  "Searching the web",
	Delegating: "Delegating to a subagent",
	Tools:      "Using tools",
	Waiting:    "Waiting on you",
	Open:       "Open",
}

func (d Doing) String() string { return doingText[d] }

// Busy reports whether the agent is working rather than waiting on the user.
func (d Doing) Busy() bool { return d != Waiting && d != Open && d != Unknown }

// Session is one tool in use.
type Session struct {
	Tool    string // product name, for example "Claude Code"
	Surface string // where it runs, for example "desktop app" or "CLI"
	Model   string // model id as the log has it; empty when unknown
	Effort  string // reasoning effort as the log has it, for example "high"; empty when unknown
	Doing   Doing
	Project string // folder name of the working directory; empty when unknown
	Started time.Time
	Updated time.Time
	FromLog bool
}
