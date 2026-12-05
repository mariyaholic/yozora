//go:build windows && yozoradev

package cli

import (
	"log"
	"time"

	"uika-resonance/internal/devagents"
	"uika-resonance/internal/discordipc"
	"uika-resonance/internal/presence"
	"uika-resonance/internal/server"
)

const appWindowTitle = "Yozora Dev"

type devSourceAdapter struct{ svc *devagents.Service }

func (a *devSourceAdapter) Poll(now time.Time) presence.DevSnapshot {
	snap := a.svc.Poll(now)
	out := presence.DevSnapshot{
		Active: snap.Active, Busy: snap.Busy, Tool: snap.Tool, Surface: snap.Surface, State: snap.State, Model: snap.Model, Effort: snap.Effort,
		Project: snap.Project, LogoURL: snap.LogoURL, Details: snap.Details, StateLine: snap.StateLine, LargeText: snap.LargeText,
		Start: snap.Start, ClientID: snap.ClientID, Priority: snap.Priority,
	}
	if snap.Active {
		out.Activity = &discordipc.Activity{
			Name: snap.Tool, Type: discordipc.TypePlaying, Details: snap.Details, State: snap.StateLine,
			Assets: &discordipc.Assets{LargeImage: snap.LogoURL, LargeText: snap.LargeText},
		}
		if snap.Start > 0 {
			out.Activity.Timestamps = &discordipc.Timestamps{Start: snap.Start}
		}
	}
	return out
}

func initDev(eng *presence.Engine, deps *server.Deps, dataDir string) {
	svc := devagents.NewService(dataDir)
	eng.Dev, deps.Dev = &devSourceAdapter{svc: svc}, svc
}

func (d *daemonTray) devProjectState() *bool {
	if svc, ok := d.dev.(*devagents.Service); ok && svc != nil {
		v := svc.GetConfig().ShowProject
		return &v
	}
	return nil
}

func (d *daemonTray) ToggleDevProjectNames() {
	if svc, ok := d.dev.(*devagents.Service); ok && svc != nil {
		go func() {
			if _, err := svc.Edit(func(cfg *devagents.Config) error {
				cfg.ShowProject = !cfg.ShowProject
				return nil
			}); err != nil {
				log.Printf("tray: save dev show_project: %v", err)
			}
		}()
	}
}
