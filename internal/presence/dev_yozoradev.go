//go:build windows && yozoradev

package presence

import (
	"strconv"
	"strings"
	"time"
)

// stepDev polls the Dev source and publishes its card. media is true when a
// music or video track is playing: the agent card then takes the slot only if
// the Dev priority lets it (devBeatsMedia), and otherwise stepDev just records
// the snapshot and returns false so the media card is handled as usual.
func (e *Engine) stepDev(now time.Time, media bool) bool {
	if e.Dev == nil {
		e.mu.Lock()
		e.dev.overMedia = false
		was := e.dev.last != nil && e.dev.last.Active
		if was {
			e.dev.needsClear = true
		}
		needsClear := e.dev.needsClear
		e.dev.last, e.dev.sentKey = nil, ""
		e.mu.Unlock()
		// With media playing, its own send replaces the agent card.
		if (was || needsClear) && !media {
			e.clear(now, "")
		}
		return false
	}
	snap := e.Dev.Poll(now)
	e.mu.Lock()
	was, prevKey, cfg := e.dev.last != nil && e.dev.last.Active, e.dev.sentKey, e.Cfg.Get()
	e.dev.last = &snap
	e.dev.overMedia = media && devBeatsMedia(snap)
	if media && !e.dev.overMedia {
		// The media card keeps the slot; the snapshot above still updates
		// for the panel.
		e.mu.Unlock()
		return false
	}
	if paused, _ := e.pausedLocked(now); paused {
		// stepPause owns clearing while sharing is paused; the snapshot above
		// still updates so the panel shows the session as it is now.
		e.mu.Unlock()
		return false
	}
	if !snap.Active || snap.Activity == nil {
		if was {
			e.dev.needsClear = true
		}
		if was || e.dev.needsClear {
			e.dev.sentKey = ""
			e.mu.Unlock()
			e.clear(now, "")
			return true
		}
		e.mu.Unlock()
		return false
	}
	e.mu.Unlock()
	clientID := strings.TrimSpace(snap.ClientID)
	if clientID == "" && cfg != nil {
		clientID = strings.TrimSpace(cfg.Discord.ClientID)
	}
	if clientID == "" {
		e.setErr("no discord.client_id configured")
		return true
	}
	key := strings.Join([]string{clientID, snap.Tool, snap.Details, snap.StateLine, snap.LogoURL, snap.State, snap.LargeText, strconv.FormatInt(snap.Start, 10)}, "\x00")
	e.mu.Lock()
	connected := e.ipc != nil && e.ipc.Alive() && (e.ipcClientID == "" || e.ipcClientID == clientID)
	lastSend, cleared := e.lastSend, e.cleared
	e.mu.Unlock()
	if key == prevKey && connected && !cleared {
		return true
	}
	minGap := 5 * time.Second
	if cfg != nil && cfg.Presence.MinUpdateSecs > 0 {
		minGap = time.Duration(cfg.Presence.MinUpdateSecs) * time.Second
	}
	if (!lastSend.IsZero() && now.Sub(lastSend) < minGap) || !e.ensureIPC(clientID, now) {
		return true
	}
	e.mu.Lock()
	ipc := e.ipc
	e.mu.Unlock()
	if ipc == nil {
		return true
	}
	if err := ipc.SetActivity(snap.Activity); err != nil {
		e.handleSendErr("dev send", err, now)
		return true
	}
	e.mu.Lock()
	e.dev.sentKey, e.dev.needsClear, e.sentID, e.published, e.publishedTrack, e.acknowledged = key, false, "", snap.Activity, nil, ipc.AcceptedPayload()
	e.lastSend, e.sends, e.cleared, e.lastArtURL = now, e.sends+1, false, snap.LogoURL
	e.mu.Unlock()
	e.setErr("")
	e.writeState()
	return true
}

// fillDevStatusLocked reports the Dev snapshot, and when onCard (nothing else
// is playing, or the agent holds the card over media) shows it as the card.
func (e *Engine) fillDevStatusLocked(s *Status, onCard bool) {
	if e.dev.last == nil {
		return
	}
	snap := *e.dev.last
	s.Dev = &snap
	if onCard && snap.Active {
		s.Playing, s.Service, s.Title, s.Artist, s.ArtURL, s.ActivityType = true, snap.Tool, snap.Details, snap.StateLine, snap.LogoURL, "playing"
	}
}

func (e *Engine) devActiveLocked() bool { return e.dev.last != nil && e.dev.last.Active }

func (e *Engine) devOverMediaLocked() bool { return e.dev.overMedia }

// devBeatsMedia reports whether the agent card takes the slot from a playing
// music or video track: always under priority "agent", and under "working"
// only while the agent is working.
func devBeatsMedia(snap DevSnapshot) bool {
	if !snap.Active || snap.Activity == nil {
		return false
	}
	switch snap.Priority {
	case "agent":
		return true
	case "working":
		return snap.Busy
	}
	return false
}
