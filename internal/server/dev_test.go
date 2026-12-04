//go:build windows && yozoradev

package server

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"

	"uika-resonance/internal/config"
	"uika-resonance/internal/devagents"
)

func TestDevServerEndpoints(t *testing.T) {
	if !IsDevBuild {
		t.Fatal("expected IsDevBuild to be true")
	}
	path := filepath.Join(t.TempDir(), "c.toml")
	_ = config.Save(config.Defaults(), path)
	cfg, _ := config.NewHolder(path)
	svc := devagents.NewService(t.TempDir())
	h := Handler(Deps{Cfg: cfg, CfgPath: path, Token: "fixture-token", Dev: svc})

	w := request(h, http.MethodGet, "/api/dev?t=fixture-token", "", false)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/dev = %d: %s", w.Code, w.Body.String())
	}
	var res struct {
		Config   devagents.Config   `json:"config"`
		Snapshot devagents.Snapshot `json:"snapshot"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatalf("decode GET /api/dev: %v", err)
	}
	if res.Config.ModelStyle != "slug" || !res.Config.ShowEffort {
		t.Fatalf("unexpected defaults: %+v", res.Config)
	}

	w2 := request(h, http.MethodPost, "/api/dev?t=fixture-token", `{"show_project":true,"model_style":"short","hide":["Cursor"]}`, true)
	if w2.Code != http.StatusOK {
		t.Fatalf("POST /api/dev = %d: %s", w2.Code, w2.Body.String())
	}
	if !svc.GetConfig().ShowProject || svc.GetConfig().ModelStyle != "short" {
		t.Fatalf("saved config not updated: %+v", svc.GetConfig())
	}
}
