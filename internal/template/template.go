//go:build windows

package template

import (
	"fmt"
	"io"
	"strings"
	"text/template"
	"time"

	"uika-resonance/internal/player"
)

const (
	MaxTextField   = 128
	MaxButtonLabel = 32
)

type Data struct {
	Title, Artist, Album, Player, Source string
	Elapsed, Duration                    float64
	Playing                              bool
	TrackNumber                          int
}

func (d Data) ElapsedFmt() string   { return fmtTime(d.Elapsed) }
func (d Data) DurationFmt() string  { return fmtTime(d.Duration) }
func (d Data) RemainingFmt() string { return fmtTime(max(d.Duration-d.Elapsed, 0)) }

func fmtTime(s float64) string {
	total := max(int(s+0.5), 0)
	if m, sec := total/60, total%60; m >= 60 {
		return fmt.Sprintf("%d:%02d:%02d", m/60, m%60, sec)
	} else {
		return fmt.Sprintf("%d:%02d", m, sec)
	}
}

func (d Data) Bar(n int, fill, empty string) string {
	n = min(max(n, 1), 32)
	if d.Duration <= 0 {
		return strings.Repeat(empty, n)
	}
	p := min(max(d.Elapsed/d.Duration, 0), 1)
	f := min(int(p*float64(n)+0.5), n)
	return strings.Repeat(fill, f) + strings.Repeat(empty, n-f)
}

func Truncate(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	if max <= 1 {
		return "…"
	}
	return string(r[:max-1]) + "…"
}

type Engine struct{ details, state, large, small, paused string }

func New(details, state, large, small, paused string) *Engine {
	if details == "" {
		details = "{{.Title}}"
	}
	if state == "" {
		state = "{{.Artist}}"
	}
	return &Engine{details, state, large, small, paused}
}

func parse(tpl string, d Data) (*template.Template, error) {
	return template.New("p").Funcs(template.FuncMap{
		"bar": d.Bar, "t": fmtTime, "lower": strings.ToLower, "upper": strings.ToUpper, "strip": strings.TrimSpace,
		"default": func(def, v string) string {
			if strings.TrimSpace(v) == "" {
				return def
			}
			return v
		},
	}).Parse(tpl)
}

func Validate(tpl string) error {
	if tpl == "" {
		return nil
	}
	d := Data{"Title", "Artist", "Album", "Player", "spotify", 61, 180, true, 1}
	t, err := parse(tpl, d)
	if err != nil {
		return err
	}
	return t.Execute(io.Discard, d)
}

func render(tpl string, d Data) string {
	if tpl == "" {
		return ""
	}
	t, err := parse(tpl, d)
	if err != nil {
		return Truncate(tpl, MaxTextField)
	}
	var b strings.Builder
	if t.Execute(&b, d) != nil {
		return ""
	}
	return Truncate(strings.TrimSpace(b.String()), MaxTextField)
}

func (e *Engine) Render(t player.Track, now time.Time) (details, state, large, small string) {
	d := Data{t.Title, t.Artist, t.Album, t.Player, t.Source, t.ElapsedSec(now), t.DurationSec, t.Playing, int(t.TrackNumber)}
	det := e.details
	if !t.Playing && e.paused != "" {
		det = e.paused
	}
	return render(det, d), render(e.state, d), render(e.large, d), render(e.small, d)
}
