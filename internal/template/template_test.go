//go:build windows

package template

import (
	"strings"
	"testing"
	"time"

	"uika-resonance/internal/player"
)

func TestTruncateBarRenderAndValidate(t *testing.T) {
	if Truncate("hello", 10) != "hello" || Truncate("日本語テスト日本語テスト", 6) != "日本語テス…" {
		t.Fatal("truncate mismatch")
	}
	if got := Truncate(strings.Repeat("a", 200), MaxTextField); len([]rune(got)) != MaxTextField || !strings.HasSuffix(got, "…") {
		t.Fatalf("long trunc len=%d", len([]rune(got)))
	}
	if (Data{Elapsed: 50, Duration: 100}).Bar(10, "▰", "▱") != "▰▰▰▰▰▱▱▱▱▱" || (Data{Elapsed: 100, Duration: 100}).Bar(10, "▰", "▱") != "▰▰▰▰▰▰▰▰▰▰" || (Data{}).Bar(4, "x", "y") != "yyyy" {
		t.Fatal("bar mismatch")
	}
	e := New("{{.Title}}", "{{.Artist}} — {{.Album}}", "{{.Album}}", "{{.Player}}", "⏸ {{.Title}}")
	tr := player.Track{Title: "Way Back Into Love", Artist: "Hugh Grant", Album: "Music And Lyrics", Player: "Spotify", Playing: true, PositionSec: 60, DurationSec: 278, LastUpdated: time.Now()}
	if d, s, l, _ := e.Render(tr, time.Now()); d != "Way Back Into Love" || s != "Hugh Grant — Music And Lyrics" || l != "Music And Lyrics" {
		t.Fatalf("render: %q %q %q", d, s, l)
	}
	tr.Playing = false
	if d, _, _, _ := e.Render(tr, time.Now()); d != "⏸ Way Back Into Love" {
		t.Fatalf("paused: %q", d)
	}
	if d, _, _, _ := New("{{.Nope", "", "", "", "").Render(player.Track{Title: "x", Playing: true}, time.Now()); d == "" {
		t.Fatal("bad template returned empty")
	}
	if d, _, _, _ := New("{{.Title}}", "", "", "", "").Render(player.Track{Title: strings.Repeat("あ", 300), Playing: true}, time.Now()); len([]rune(d)) > MaxTextField {
		t.Fatalf("overflow: %d", len([]rune(d)))
	}
	for _, ok := range []string{"", "{{.Title}}", "⏸ {{.Title}} {{.ElapsedFmt}}/{{.DurationFmt}}", `{{bar 8 "▰" "▱"}}`, `{{default "Unknown" .Artist | upper}}`} {
		if err := Validate(ok); err != nil {
			t.Errorf("Validate(%q) = %v", ok, err)
		}
	}
	for _, bad := range []string{"{{.Title", "{{.Nope}}", "{{nosuchfunc .Title}}", "{{end}}", "{{if .Playing}}x"} {
		if Validate(bad) == nil {
			t.Errorf("Validate(%q) accepted", bad)
		}
	}
}
