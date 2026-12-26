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

	"github.com/fes-system/fes/platform/embedded/fesos/shell"
)

const (
	defaultDmesgLines = 200
	maxDmesgLines     = 2000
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

// Maintenance configures optional FesOS on-kit maintenance capabilities on :8080.
type Maintenance struct {
	Screenshot func(ctx context.Context) ([]byte, error)
	Dmesg      func(lines int) string
	Backup     func(ctx context.Context) (zipBytes []byte, filename string, err error)
	Restore    func(ctx context.Context, zipBytes []byte, dryRun bool) (RestoreSummary, error)
}

type maintenanceCaps struct {
	Screenshot bool `json:"screenshot"`
	Dmesg      bool `json:"dmesg"`
	Backup     bool `json:"backup"`
	Restore    bool `json:"restore"`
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

// SetMaintenance registers or replaces optional on-kit maintenance callbacks.
func (s *Server) SetMaintenance(m *Maintenance) {
	if s == nil {
		return
	}
	cp := cloneMaintenance(m)
	s.mu.Lock()
	s.maint = cp
	s.mu.Unlock()
}

func (s *Server) maintenanceSnapshot() *Maintenance {
	s.mu.Lock()
	m := s.maint
	s.mu.Unlock()
	return m
}

func (s *Server) maintenanceCaps() *maintenanceCaps {
	m := s.maintenanceSnapshot()
	if m == nil {
		return nil
	}
	return &maintenanceCaps{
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

func (s *Server) maintenanceScreenshot(w http.ResponseWriter, r *http.Request) {
	m := s.maintenanceSnapshot()
	if m == nil || m.Screenshot == nil {
		writeError(w, http.StatusNotImplemented, "NOT_IMPLEMENTED", "screenshot capture is not available")
		return
	}
	pngBytes, err := m.Screenshot(r.Context())
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "UNAVAILABLE", err.Error())
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Content-Disposition", `attachment; filename="fes-screenshot.png"`)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(pngBytes)
}

func (s *Server) maintenanceDmesg(w http.ResponseWriter, r *http.Request) {
	m := s.maintenanceSnapshot()
	if m == nil || m.Dmesg == nil {
		writeError(w, http.StatusNotImplemented, "NOT_IMPLEMENTED", "console log is not available")
		return
	}
	lines := defaultDmesgLines
	if raw := strings.TrimSpace(r.URL.Query().Get("lines")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "lines must be a positive integer")
			return
		}
		if n > maxDmesgLines {
			n = maxDmesgLines
		}
		lines = n
	}
	body := m.Dmesg(lines)
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, body)
}

func (s *Server) maintenanceBackup(w http.ResponseWriter, r *http.Request) {
	m := s.maintenanceSnapshot()
	if m == nil || m.Backup == nil {
		writeError(w, http.StatusNotImplemented, "NOT_IMPLEMENTED", "backup is not available")
		return
	}
	s.maintMu.Lock()
	zipBytes, filename, err := m.Backup(r.Context())
	s.maintMu.Unlock()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "BACKUP_FAILED", err.Error())
		return
	}
	filename = sanitizeDownloadFilename(filename, "fes-backup.zip")
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(zipBytes)
}

func (s *Server) maintenanceRestore(w http.ResponseWriter, r *http.Request) {
	m := s.maintenanceSnapshot()
	if m == nil || m.Restore == nil {
		writeError(w, http.StatusNotImplemented, "NOT_IMPLEMENTED", "restore is not available")
		return
	}
	dryFlag := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("dry_run")))
	dryRun := dryFlag == "1" || dryFlag == "true"

	if r.ContentLength > shell.MaxBackupArchiveSize {
		writeError(w, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "backup archive exceeds size limit")
		return
	}
	limited := http.MaxBytesReader(w, r.Body, shell.MaxBackupArchiveSize)
	raw, err := io.ReadAll(limited)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "backup archive exceeds size limit")
			return
		}
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "could not read backup archive")
		return
	}
	if len(raw) == 0 {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "backup archive is empty")
		return
	}

	s.maintMu.Lock()
	summary, err := m.Restore(r.Context(), raw, dryRun)
	s.maintMu.Unlock()
	if err != nil {
		if errors.Is(err, shell.ErrInvalidBackup) {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, "RESTORE_FAILED", err.Error())
		return
	}
	if summary.Files == nil {
		summary.Files = []RestoreFileSummary{}
	}
	writeJSON(w, http.StatusOK, summary)
}
