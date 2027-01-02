// SPDX-License-Identifier: GPL-3.0-or-later

package contentpage

import "github.com/fes-system/fes/sources/software/contentpage"

// RestoreFileSummary describes one verified file in a backup archive.
type RestoreFileSummary = contentpage.RestoreFileSummary

// RestoreSummary reports the result of inspecting or restoring a backup archive.
type RestoreSummary = contentpage.RestoreSummary

// Maintenance configures optional FesOS on-kit maintenance capabilities on :8080.
type Maintenance = contentpage.Maintenance

type maintenanceCaps = contentpage.MaintenanceCaps

// SetMaintenance registers or replaces optional on-kit maintenance callbacks.
func (s *Server) SetMaintenance(m *Maintenance) {
	if s == nil {
		return
	}
	s.maint.Set(m)
}
