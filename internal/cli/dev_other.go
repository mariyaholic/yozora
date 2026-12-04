//go:build windows && !yozoradev

package cli

import (
	"uika-resonance/internal/presence"
	"uika-resonance/internal/server"
)

const appWindowTitle = "Yozora"

func initDev(*presence.Engine, *server.Deps, string) {}

func (d *daemonTray) devProjectState() *bool { return nil }

func (d *daemonTray) ToggleDevProjectNames() {}
