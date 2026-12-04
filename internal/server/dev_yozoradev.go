//go:build windows && yozoradev

package server

import (
	"net/http"
	"time"

	"uika-resonance/internal/devagents"
)

const IsDevBuild = true

func RegisterDev(mux *http.ServeMux, d Deps, auth func(http.HandlerFunc) http.HandlerFunc) {
	mux.HandleFunc("/api/dev", auth(func(w http.ResponseWriter, r *http.Request) {
		service, ok := d.Dev.(*devagents.Service)
		if !ok || service == nil {
			http.Error(w, "dev agents service not configured", http.StatusServiceUnavailable)
			return
		}
		if r.Method == http.MethodPost {
			cfg := service.GetConfig()
			if !decodeStrict(w, r, 16384, &cfg) {
				http.Error(w, "invalid dev config", http.StatusBadRequest)
				return
			}
			if err := service.Save(cfg); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
		} else if r.Method != http.MethodGet {
			http.Error(w, "method", http.StatusMethodNotAllowed)
			return
		}
		var snap any
		if r.Method == http.MethodGet && d.Engine != nil {
			snap = d.Engine.Status().Dev
		}
		if snap == nil {
			snap = service.Poll(time.Now())
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, map[string]any{"config": service.GetConfig(), "snapshot": snap})
	}))
}
