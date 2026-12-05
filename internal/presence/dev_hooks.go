//go:build windows

package presence

import (
	"time"

	"uika-resonance/internal/discordipc"
)

type DevSnapshot struct {
	Active    bool                 `json:"active"`
	Busy      bool                 `json:"busy"`
	Tool      string               `json:"tool,omitempty"`
	Surface   string               `json:"surface,omitempty"`
	State     string               `json:"state,omitempty"`
	Model     string               `json:"model,omitempty"`
	Effort    string               `json:"effort,omitempty"`
	Project   string               `json:"project,omitempty"`
	LogoURL   string               `json:"logo_url,omitempty"`
	Details   string               `json:"details,omitempty"`
	StateLine string               `json:"state_line,omitempty"`
	LargeText string               `json:"large_text,omitempty"`
	Start     int64                `json:"start,omitempty"`
	ClientID  string               `json:"client_id,omitempty"`
	Priority  string               `json:"priority,omitempty"`
	Activity  *discordipc.Activity `json:"-"`
}

type DevSource interface {
	Poll(now time.Time) DevSnapshot
}

type devState struct {
	last       *DevSnapshot
	sentKey    string
	needsClear bool
	// overMedia is true while an agent session holds the card although
	// music or video is playing, per the Dev priority setting.
	overMedia bool
}
