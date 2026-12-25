package hostapi

import (
	"embed"
	"net/http"
	"path"
	"strings"

	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/protocol"
)

//go:embed monitorassets/*
var monitorAssetsFS embed.FS

const (
	monitorCSP = "default-src 'self'; img-src 'self' data: blob: http: https:; media-src 'self'; style-src 'self'; script-src 'self'; connect-src 'self' http: https:; worker-src 'self'"

	monitorAssetsPrefix = "/monitor/assets/"
)

var monitorAssetContentTypes = map[string]string{
	".html": "text/html; charset=utf-8",
	".css":  "text/css; charset=utf-8",
	".js":   "text/javascript; charset=utf-8",
}

func registerMonitorStatusRoutes(mux *http.ServeMux, service Service) {
	mux.HandleFunc("GET /api/v1/status", func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		if target := r.URL.Query().Get("target"); target != "" {
			if !configuredSessionTarget(service, target) {
				writeError(w, http.StatusNotFound, string(protocol.CodeTargetNotFound), "target is not configured")
				return
			}
			ctx = fogcast.WithSessionTarget(ctx, target)
		}
		status, err := service.Status(ctx)
		if err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": apiError{Code: "TARGET_UNAVAILABLE", Message: "target status is unavailable"}, "connection": targetConnection(service, r.URL.Query().Get("target"))})
			return
		}
		connection := targetConnection(service, r.URL.Query().Get("target"))
		if targetID := fogcast.PairedTargetFromContext(r.Context()); targetID != "" {
			state := "connected"
			if status.State == "" {
				state = "disconnected"
			}
			connection = &fogcast.TargetConnection{TargetID: targetID, State: state}
		}
		result := statusResult{State: status.State, GameID: status.GameID, System: status.System, Connection: connection, QuietJob: status.QuietJob}
		if status.ObservedCore != nil {
			result.Core = status.ObservedCore
		} else {
			result.Core = status.ExpectedCore
		}
		if status.LastError != nil {
			result.Error = &apiError{Code: string(status.LastError.Code), Message: publicErrorMessage(status.LastError.Code)}
			if status.LastError.Code == protocol.CodeDreamcastMemoryFault {
				result.Error.Message = protocol.DreamcastMemoryNotice(status.State)
			}
		}
		writeJSON(w, http.StatusOK, result)
	})
	mux.HandleFunc("GET /api/v1/targets", func(w http.ResponseWriter, r *http.Request) {
		type targetSummary struct {
			Name     string `json:"name"`
			TargetID string `json:"target_id"`
			Enabled  bool   `json:"enabled"`
			Selected bool   `json:"selected"`
		}
		selected := ""
		if sel, ok := service.(interface{ SelectedTargetConfig() fogcast.TargetConfig }); ok {
			selected = sel.SelectedTargetConfig().Name
		}
		items := []targetSummary{}
		if lister, ok := service.(interface{ ConfiguredTargets() []fogcast.TargetConfig }); ok {
			for _, t := range lister.ConfiguredTargets() {
				if t.Name == "" {
					continue
				}
				items = append(items, targetSummary{
					Name:     t.Name,
					TargetID: t.TargetID,
					Enabled:  t.Enabled,
					Selected: t.Name == selected,
				})
			}
		} else if sel, ok := service.(interface{ SelectedTargetConfig() fogcast.TargetConfig }); ok {
			if t := sel.SelectedTargetConfig(); t.Name != "" {
				items = append(items, targetSummary{
					Name:     t.Name,
					TargetID: t.TargetID,
					Enabled:  t.Enabled,
					Selected: true,
				})
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"selected": selected, "targets": items})
	})
}

func monitorUIHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "monitor is read-only")
			return
		}
		var name string
		switch {
		case r.URL.Path == "/monitor" || r.URL.Path == "/monitor/":
			name = "index.html"
		case strings.HasPrefix(r.URL.Path, monitorAssetsPrefix):
			raw := strings.TrimPrefix(r.URL.Path, monitorAssetsPrefix)
			if raw == "" || strings.Contains(raw, "/") || strings.Contains(raw, "\\") || strings.Contains(raw, "..") {
				http.NotFound(w, r)
				return
			}
			name = raw
		default:
			http.NotFound(w, r)
			return
		}
		ext := strings.ToLower(path.Ext(name))
		contentType, ok := monitorAssetContentTypes[ext]
		if !ok {
			http.NotFound(w, r)
			return
		}
		data, err := monitorAssetsFS.ReadFile("monitorassets/" + name)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", monitorCSP)
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusOK)
			return
		}
		_, _ = w.Write(data)
	})
}

// MonitorHandler serves the loopback-only multi-kit live monitoring web app and its embedded assets.
func MonitorHandler() http.Handler {
	return noStore(rejectUnexpectedHost(monitorUIHandler()))
}

// NewMonitorServerHandler serves the read-only multi-kit live monitoring web app
// and read-only stream/status routes for an opt-in LAN listener (--monitor-listen).
// Control, launch, stop, upload, and library routes are intentionally not mounted.
func NewMonitorServerHandler(service Service, hub *StreamHub) http.Handler {
	if service == nil {
		panic("hostapi: nil service")
	}
	if hub == nil {
		hub = NewStreamHub()
	}
	mux := http.NewServeMux()
	ui := monitorUIHandler()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		http.Redirect(w, r, "/monitor", http.StatusFound)
	})
	mux.Handle("/monitor", ui)
	mux.Handle("/monitor/", ui)
	registerMonitorStatusRoutes(mux, service)
	registerDisplayFrameRoutes(mux, service, hub)
	registerAudioStreamRoutes(mux, service, hub)
	registerAVStreamRoutes(mux, service)
	return noStore(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "monitor listener is read-only")
			return
		}
		mux.ServeHTTP(w, r)
	}))
}
