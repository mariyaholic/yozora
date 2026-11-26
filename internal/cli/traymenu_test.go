//go:build windows

package cli

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"
	"testing/synctest"
	"time"

	"uika-resonance/internal/config"
	"uika-resonance/internal/player"
	"uika-resonance/internal/presence"
	"uika-resonance/internal/server"
)

func newMenuTray(t *testing.T) (*daemonTray, *config.Holder) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.toml")
	c := config.Defaults()
	c.Sources.Blocked = []string{"twitch"}
	if err := config.Save(c, path); err != nil {
		t.Fatal(err)
	}
	h, err := config.NewHolder(path)
	if err != nil {
		t.Fatal(err)
	}
	return &daemonTray{cfg: h, eng: presence.New(h, nil, nil, nil, "")}, h
}

func TestTrayMenuStateFollowsSavedSwitchesAndPause(t *testing.T) {
	d, _ := newMenuTray(t)
	st := d.MenuState()
	if !st.Sources["youtube"] || st.Sources["twitch"] || !st.Sources["youtube_tabs"] || st.Paused || st.CanHide || st.Hidden {
		t.Fatalf("state = %+v", st)
	}
	d.PauseFor(time.Hour)
	if !d.MenuState().Paused {
		t.Fatal("pause not reflected")
	}
	d.Resume()
	d.PauseUntilResumed()
	if !d.MenuState().Paused {
		t.Fatal("open pause not reflected")
	}
	d.Resume()
	if d.MenuState().Paused {
		t.Fatal("resume not reflected")
	}
}

func TestTraySwitchSavesThroughConfig(t *testing.T) {
	d, h := newMenuTray(t)
	d.SetSource("twitch", true)
	d.SetSource("youtube_tabs", false)
	deadline := time.Now().Add(5 * time.Second)
	for {
		s := d.MenuState()
		if s.Sources["twitch"] && !s.Sources["youtube_tabs"] {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("switches never saved: %+v", s)
		}
		time.Sleep(20 * time.Millisecond)
	}
	loaded, err := config.Load(h.Path())
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Sources.Blocked) != 1 || loaded.Sources.Blocked[0] != "youtube_tabs" {
		t.Fatalf("saved blocked = %v", loaded.Sources.Blocked)
	}
}

func TestTrayHidesAndUnhidesTrackFromMenuSnapshot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d, holder := newMenuTray(t)
		tracks := make(chan player.Track, 1)
		d.eng = presence.New(holder, nil, nil, tracks, "")
		d.eng.Art = nil
		d.PauseUntilResumed()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go d.eng.Run(ctx)
		play := func(title, artist string) {
			t.Helper()
			tracks <- player.Track{Source: "spotifyapi", Title: title, Artist: artist, Playing: true, LastUpdated: time.Now()}
			time.Sleep(time.Second)
			synctest.Wait()
			if st := d.MenuState(); st.Title != title || st.Artist != artist {
				t.Fatalf("current menu state = %+v, want %q by %q", st, title, artist)
			}
		}
		play("Night Walk (Live)", "Mira")

		st := d.MenuState()
		if !st.CanHide || st.Hidden {
			t.Fatalf("initial menu state = %+v", st)
		}
		if st := (&daemonTray{eng: d.eng}).MenuState(); st.CanHide {
			t.Fatalf("menu state without config = %+v", st)
		}
		play("Day Walk", "Ada")
		d.HideTrack(st.Title, st.Artist)
		synctest.Wait()
		exact := player.HiddenRule{Artist: "Mira", Title: "Night Walk (Live)"}
		if got := holder.Get().Sources.Hidden; !reflect.DeepEqual(got, []player.HiddenRule{exact}) {
			t.Fatalf("hidden rules = %+v, want %+v", got, exact)
		}
		if st := d.MenuState(); st.Hidden {
			t.Fatalf("replacement track became hidden: %+v", st)
		}
		unrelated := player.HiddenRule{Title: "Day Walk"}
		for _, rule := range []player.HiddenRule{{Artist: "Mira"}, {Title: "* (Live)"}, unrelated} {
			if err := server.AddHiddenRule(holder.Path(), holder, rule); err != nil {
				t.Fatal(err)
			}
		}
		play("Night Walk (Live)", "Mira")
		st = d.MenuState()
		if !st.CanHide || !st.Hidden {
			t.Fatalf("hidden menu state = %+v", st)
		}
		play("Day Walk", "Ada")
		d.UnhideTrack(st.Title, st.Artist)
		synctest.Wait()
		saved, err := config.Load(holder.Path())
		if err != nil {
			t.Fatal(err)
		}
		if want := []player.HiddenRule{unrelated}; !reflect.DeepEqual(saved.Sources.Hidden, want) ||
			!reflect.DeepEqual(holder.Get().Sources.Hidden, want) {
			t.Fatalf("after showing track, disk rules = %+v, holder rules = %+v", saved.Sources.Hidden, holder.Get().Sources.Hidden)
		}
		if st := d.MenuState(); !st.CanHide || !st.Hidden {
			t.Fatalf("replacement track status after showing the menu track = %+v", st)
		}
		play("Night Walk (Live)", "Mira")
		if st := d.MenuState(); !st.CanHide || st.Hidden {
			t.Fatalf("menu state after showing track = %+v", st)
		}
	})
}
