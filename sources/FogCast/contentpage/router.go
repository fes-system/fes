// SPDX-License-Identifier: GPL-3.0-or-later

package contentpage

import "net/http"

// Routes configures the API handlers mounted behind Auth on the LAN content page.
// Nil optional handlers are not registered (returning 404). Callers that want
// unconfigured maintenance endpoints to return 501 pass a non-nil MaintenanceHandler.
type Routes struct {
	State            http.HandlerFunc
	Upload           http.HandlerFunc
	UploadBIOS       http.HandlerFunc
	DeleteGame       http.HandlerFunc
	Cleanup          http.HandlerFunc
	FindShareServers http.HandlerFunc
	ListShares       http.HandlerFunc
	AddShare         http.HandlerFunc
	RemoveShare      http.HandlerFunc
	Maintenance      *MaintenanceHandler
}

// NewHandler returns the shared HTTP handler serving the LAN content page HTML,
// auth endpoints, and all non-nil authorized API routes with Cache-Control: no-store.
func NewHandler(auth *Auth, routes Routes) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", CSP)
		w.Header().Set("X-Frame-Options", "DENY")
		_, _ = w.Write(HTML)
	})
	mux.HandleFunc("POST /api/login", auth.HandleLogin)
	mux.HandleFunc("POST /api/logout", auth.Authorized(auth.HandleLogout))
	if routes.State != nil {
		mux.HandleFunc("GET /api/state", auth.Authorized(routes.State))
	}
	if routes.Upload != nil {
		mux.HandleFunc("PUT /api/upload", auth.Authorized(routes.Upload))
	}
	if routes.UploadBIOS != nil {
		mux.HandleFunc("PUT /api/bios", auth.Authorized(routes.UploadBIOS))
	}
	if routes.DeleteGame != nil {
		mux.HandleFunc("DELETE /api/games/{id}", auth.Authorized(routes.DeleteGame))
	}
	if routes.Cleanup != nil {
		mux.HandleFunc("POST /api/cleanup", auth.Authorized(routes.Cleanup))
	}
	if routes.FindShareServers != nil {
		mux.HandleFunc("GET /api/shares/servers", auth.Authorized(routes.FindShareServers))
	}
	if routes.ListShares != nil {
		mux.HandleFunc("POST /api/shares/list", auth.Authorized(routes.ListShares))
	}
	if routes.AddShare != nil {
		mux.HandleFunc("POST /api/shares", auth.Authorized(routes.AddShare))
	}
	if routes.RemoveShare != nil {
		mux.HandleFunc("DELETE /api/shares/{id}", auth.Authorized(routes.RemoveShare))
	}
	if routes.Maintenance != nil {
		mux.HandleFunc("GET /api/maintenance/screenshot", auth.Authorized(routes.Maintenance.HandleScreenshot))
		mux.HandleFunc("GET /api/maintenance/dmesg", auth.Authorized(routes.Maintenance.HandleDmesg))
		mux.HandleFunc("GET /api/maintenance/backup", auth.Authorized(routes.Maintenance.HandleBackup))
		mux.HandleFunc("POST /api/maintenance/restore", auth.Authorized(routes.Maintenance.HandleRestore))
	}
	return NoStore(mux)
}
