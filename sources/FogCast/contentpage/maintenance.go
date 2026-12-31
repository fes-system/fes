// SPDX-License-Identifier: GPL-3.0-or-later

package contentpage

import (
	"context"
	"errors"
	"io"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
)

const (
	defaultDmesgLines = 200
	// MaxDmesgLines caps the lines returned by /api/maintenance/dmesg.
	MaxDmesgLines     = 2000
)

// RestoreFileSummary describes one verified file in a backup archive.
type RestoreFileSummary struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// RestoreSummary reports the result of inspecting or restoring a backup archive.
type RestoreSummary struct {
	DryRun     bool                 `json:"dry_run"`
	Created    string               `json:"created,omitempty"`
	TotalBytes int64                `json:"total_bytes"`
	Files      []RestoreFileSummary `json:"files"`
}

// Maintenance configures optional on-kit maintenance capabilities on the LAN content page.
type Maintenance struct {
	Screenshot func(ctx context.Context) ([]byte, error)
	Dmesg      func(lines int) string
	Backup     func(ctx context.Context) (zipBytes []byte, filename string, err error)
	Restore    func(ctx context.Context, zipBytes []byte, dryRun bool) (RestoreSummary, error)
}

// MaintenanceCaps describes which maintenance callbacks are currently wired.
type MaintenanceCaps struct {
	Screenshot bool `json:"screenshot"`
	Dmesg      bool `json:"dmesg"`
	Backup     bool `json:"backup"`
	Restore    bool `json:"restore"`
}

// MaintenanceHandler serves screenshot, dmesg, backup, and restore endpoints
// with shared validation, headers, and serialization.
type MaintenanceHandler struct {
	mu              sync.Mutex
	actionMu        sync.Mutex
	maint           *Maintenance
	isInvalidBackup func(error) bool
}

// NewMaintenanceHandler creates a handler wrapping m. If isInvalidBackup is
// non-nil, matching errors from Restore are returned as 400 BAD_REQUEST in
// addition to ErrInvalidBackup.
func NewMaintenanceHandler(m *Maintenance, isInvalidBackup func(error) bool) *MaintenanceHandler {
	return &MaintenanceHandler{
		maint:           cloneMaintenance(m),
		isInvalidBackup: isInvalidBackup,
	}
}

func cloneMaintenance(m *Maintenance) *Maintenance {
	if m == nil {
		return nil
	}
	cp := *m
	if cp.Screenshot == nil && cp.Dmesg == nil && cp.Backup == nil && cp.Restore == nil {
		return nil
	}
	return &cp
}

// Set replaces the registered maintenance callbacks.
func (h *MaintenanceHandler) Set(m *Maintenance) {
	if h == nil {
		return
	}
	cp := cloneMaintenance(m)
	h.mu.Lock()
	h.maint = cp
	h.mu.Unlock()
}

func (h *MaintenanceHandler) snapshot() *Maintenance {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	m := h.maint
	h.mu.Unlock()
	return m
}

// Caps returns the currently enabled maintenance capabilities, or nil when none are configured.
func (h *MaintenanceHandler) Caps() *MaintenanceCaps {
	m := h.snapshot()
	if m == nil {
		return nil
	}
	return &MaintenanceCaps{
		Screenshot: m.Screenshot != nil,
		Dmesg:      m.Dmesg != nil,
		Backup:     m.Backup != nil,
		Restore:    m.Restore != nil,
	}
}

func sanitizeDownloadFilename(name, fallback string) string {
	name = strings.TrimSpace(name)
	name = strings.ReplaceAll(name, "\\", "/")
	name = path.Base(name)
	name = strings.Map(func(r rune) rune {
		if r == '"' || r == '\r' || r == '\n' || r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, name)
	if name == "" || name == "." || name == "/" || name == ".." {
		return fallback
	}
	return name
}

// HandleScreenshot serves GET /api/maintenance/screenshot.
func (h *MaintenanceHandler) HandleScreenshot(w http.ResponseWriter, r *http.Request) {
	m := h.snapshot()
	if m == nil || m.Screenshot == nil {
		WriteError(w, http.StatusNotImplemented, "NOT_IMPLEMENTED", "screenshot capture is not available")
		return
	}
	pngBytes, err := m.Screenshot(r.Context())
	if err != nil {
		WriteError(w, http.StatusServiceUnavailable, "UNAVAILABLE", err.Error())
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Content-Disposition", `attachment; filename="fes-screenshot.png"`)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(pngBytes)
}

// HandleDmesg serves GET /api/maintenance/dmesg.
func (h *MaintenanceHandler) HandleDmesg(w http.ResponseWriter, r *http.Request) {
	m := h.snapshot()
	if m == nil || m.Dmesg == nil {
		WriteError(w, http.StatusNotImplemented, "NOT_IMPLEMENTED", "console log is not available")
		return
	}
	lines := defaultDmesgLines
	if raw := strings.TrimSpace(r.URL.Query().Get("lines")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "lines must be a positive integer")
			return
		}
		if n > MaxDmesgLines {
			n = MaxDmesgLines
		}
		lines = n
	}
	body := m.Dmesg(lines)
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, body)
}

// HandleBackup serves GET /api/maintenance/backup.
func (h *MaintenanceHandler) HandleBackup(w http.ResponseWriter, r *http.Request) {
	m := h.snapshot()
	if m == nil || m.Backup == nil {
		WriteError(w, http.StatusNotImplemented, "NOT_IMPLEMENTED", "backup is not available")
		return
	}
	h.actionMu.Lock()
	zipBytes, filename, err := m.Backup(r.Context())
	h.actionMu.Unlock()
	if err != nil {
		WriteError(w, http.StatusInternalServerError, "BACKUP_FAILED", err.Error())
		return
	}
	filename = sanitizeDownloadFilename(filename, "fes-backup.zip")
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(zipBytes)
}

// HandleRestore serves POST /api/maintenance/restore.
func (h *MaintenanceHandler) HandleRestore(w http.ResponseWriter, r *http.Request) {
	m := h.snapshot()
	if m == nil || m.Restore == nil {
		WriteError(w, http.StatusNotImplemented, "NOT_IMPLEMENTED", "restore is not available")
		return
	}
	dryFlag := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("dry_run")))
	dryRun := dryFlag == "1" || dryFlag == "true"

	if r.ContentLength > MaxBackupArchiveSize {
		WriteError(w, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "backup archive exceeds size limit")
		return
	}
	limited := http.MaxBytesReader(w, r.Body, MaxBackupArchiveSize)
	raw, err := io.ReadAll(limited)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			WriteError(w, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "backup archive exceeds size limit")
			return
		}
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "could not read backup archive")
		return
	}
	if len(raw) == 0 {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "backup archive is empty")
		return
	}

	h.actionMu.Lock()
	summary, err := m.Restore(r.Context(), raw, dryRun)
	h.actionMu.Unlock()
	if err != nil {
		if errors.Is(err, ErrInvalidBackup) || (h.isInvalidBackup != nil && h.isInvalidBackup(err)) {
			WriteError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
			return
		}
		WriteError(w, http.StatusInternalServerError, "RESTORE_FAILED", err.Error())
		return
	}
	if summary.Files == nil {
		summary.Files = []RestoreFileSummary{}
	}
	WriteJSON(w, http.StatusOK, summary)
}
