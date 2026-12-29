package tenfoot

import (
	"encoding/hex"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/ui/shared"
)

func (a *App) settingsCatalogSourcesSummaryLocked() string {
	if a.catalogSourcesSvc == nil {
		return "Unavailable"
	}
	sources := a.catalogSourcesSvc.ListSources()
	enabled := 0
	for _, s := range sources {
		if s.Enabled {
			enabled++
		}
	}
	disabled := len(sources) - enabled
	if disabled > 0 {
		return fmt.Sprintf("%d enabled  ·  %d disabled", enabled, disabled)
	}
	if enabled == 1 {
		return "1 enabled"
	}
	return fmt.Sprintf("%d enabled", enabled)
}

func (a *App) settingsCatalogSourcesRowsLocked() []SettingsRow {
	var rows []SettingsRow
	if a.catalogSourcesSvc != nil {
		for _, src := range a.catalogSourcesSvc.ListSources() {
			rowID := catalogSourceRowPrefix + src.ID
			label := strings.TrimSpace(src.Label)
			if label == "" {
				label = src.ID
			}
			state := "Enabled"
			if !src.Enabled {
				state = "Disabled"
			}
			var val string
			switch {
			case a.settingsConfirm == rowID:
				val = a.padHintLocked("A again to remove")
			case src.Official:
				val = "Official  ·  " + state
			case src.Error != "":
				val = state + "  ·  " + src.Error
			case strings.TrimSpace(src.BaseURL) != "":
				val = state + "  ·  " + src.BaseURL
			default:
				val = state
			}
			rows = append(rows, SettingsRow{ID: rowID, Label: label, Value: val})
		}
	}
	rows = append(rows, SettingsRow{
		ID:    "add-catalog-source",
		Label: "Add catalog source",
		Value: "URL + Ed25519 public key",
	})
	return rows
}

func parseCatalogSourceRowID(id string) (string, bool) {
	return strings.CutPrefix(id, catalogSourceRowPrefix)
}

func (a *App) findCatalogSourceLocked(id string) (CatalogSourceInfo, bool) {
	if a.catalogSourcesSvc == nil {
		return CatalogSourceInfo{}, false
	}
	for _, src := range a.catalogSourcesSvc.ListSources() {
		if src.ID == id {
			return src, true
		}
	}
	return CatalogSourceInfo{}, false
}

func (a *App) handleCatalogSourceRowLocked(cmd Command, rowID, sourceID string) {
	src, ok := a.findCatalogSourceLocked(sourceID)
	if !ok {
		a.settingsStatus = "catalog source not found"
		a.status = a.settingsStatus
		return
	}
	switch cmd {
	case CmdDetails, CmdSearch, CmdSortCycle:
		if src.Official || src.ID == corecatalog.ExperimentalSourceID {
			a.settingsConfirm = ""
			a.settingsStatus = "Built-in source cannot be removed"
			a.status = a.settingsStatus
			return
		}
		if a.settingsConfirm != rowID {
			a.settingsConfirm = rowID
			a.settingsStatus = "Select or Details again to remove " + sourceID
			a.status = a.settingsStatus
			return
		}
		a.removeCatalogSourceLocked(sourceID)
	case CmdSelect:
		if !src.Official && a.settingsConfirm == rowID {
			a.removeCatalogSourceLocked(sourceID)
			return
		}
		a.settingsConfirm = ""
		a.toggleCatalogSourceEnabledLocked(src)
	case CmdLeft, CmdRight:
		a.settingsConfirm = ""
		a.toggleCatalogSourceEnabledLocked(src)
	}
}

func (a *App) toggleCatalogSourceEnabledLocked(src CatalogSourceInfo) {
	if a.catalogSourcesSvc == nil {
		return
	}
	next := !src.Enabled
	if err := a.catalogSourcesSvc.SetSourceEnabled(src.ID, next); err != nil {
		a.settingsStatus = err.Error()
		a.status = a.settingsStatus
		return
	}
	label := strings.TrimSpace(src.Label)
	if label == "" {
		label = src.ID
	}
	if next {
		a.settingsStatus = "Enabled " + label
	} else {
		a.settingsStatus = "Disabled " + label
	}
	a.status = a.settingsStatus
	a.refreshSettingsUpdatesLocked(true)
}

func (a *App) removeCatalogSourceLocked(sourceID string) {
	if a.catalogSourcesSvc == nil {
		return
	}
	a.settingsConfirm = ""
	if err := a.catalogSourcesSvc.RemoveSource(sourceID); err != nil {
		a.settingsStatus = err.Error()
		a.status = a.settingsStatus
		return
	}
	a.settingsStatus = "Removed " + sourceID
	a.status = a.settingsStatus
	a.clampSettingsIndexLocked()
	a.refreshSettingsUpdatesLocked(true)
}

func (a *App) startAddCatalogSourceWizardLocked() {
	if a.catalogSourcesSvc == nil {
		a.settingsStatus = "catalog sources unavailable"
		a.status = a.settingsStatus
		return
	}
	a.catalogSourceDraftLabel = ""
	a.catalogSourceDraftURL = ""
	a.openSettingsTextOSKLocked(settingsOSKCatalogSourceLabel, "")
}

func (a *App) openSettingsTextOSKLocked(kind settingsOSKKind, initial string) {
	a.settingsOSKKind = kind
	a.settingsOSKIndex = 0
	a.settingsOSKIsAdd = true
	a.settingsOSKField = shared.TextField{Buffer: initial}
	a.settingsOSKField.OSK.Reset()
	if kind == settingsOSKCatalogSourceURL || kind == settingsOSKCatalogSourceKey {
		a.settingsOSKField.OSK.CyclePage(1)
	}
	a.settingsStatus = ""
}

func (a *App) submitCatalogSourceLabelOSKLocked() {
	label := strings.TrimSpace(a.settingsOSKField.Buffer)
	if label == "" {
		a.settingsStatus = "catalog source name is required"
		a.status = a.settingsStatus
		return
	}
	a.catalogSourceDraftLabel = label
	a.openSettingsTextOSKLocked(settingsOSKCatalogSourceURL, a.catalogSourceDraftURL)
}

func (a *App) submitCatalogSourceURLOSKLocked() {
	rawURL := strings.TrimSpace(a.settingsOSKField.Buffer)
	if rawURL == "" {
		a.settingsStatus = "catalog source URL is required"
		a.status = a.settingsStatus
		return
	}
	if strings.HasPrefix(rawURL, "https://") {
		if parsed, err := url.Parse(rawURL); err != nil || parsed.Host == "" {
			a.settingsStatus = "catalog source URL must be a valid https:// URL or absolute directory"
			a.status = a.settingsStatus
			return
		}
	} else if !filepath.IsAbs(rawURL) {
		a.settingsStatus = "catalog source URL must be https:// or an absolute directory"
		a.status = a.settingsStatus
		return
	}
	a.catalogSourceDraftURL = rawURL
	a.openSettingsTextOSKLocked(settingsOSKCatalogSourceKey, "")
}

func (a *App) submitCatalogSourceKeyOSKLocked() {
	if a.catalogSourcesSvc == nil {
		a.clearCatalogSourceDraftLocked()
		a.closeSettingsOSKLocked()
		return
	}
	keyHex := strings.ToLower(strings.TrimSpace(a.settingsOSKField.Buffer))
	rawKey, err := hex.DecodeString(keyHex)
	if err != nil || len(rawKey) != 32 {
		a.settingsStatus = "Ed25519 public key must be 64 hex characters"
		a.status = a.settingsStatus
		return
	}
	label := strings.TrimSpace(a.catalogSourceDraftLabel)
	baseURL := strings.TrimSpace(a.catalogSourceDraftURL)
	id := nextCatalogSourceID(label, a.catalogSourcesSvc.ListSources())
	if err := a.catalogSourcesSvc.AddSource(CatalogSourceInfo{
		ID:           id,
		Label:        label,
		BaseURL:      baseURL,
		Channel:      normalizeUpdateChannel(a.updateChannel),
		PublicKeyHex: keyHex,
		Official:     false,
		Enabled:      true,
	}); err != nil {
		a.settingsStatus = err.Error()
		a.status = a.settingsStatus
		return
	}
	a.clearCatalogSourceDraftLocked()
	a.closeSettingsOSKLocked()
	a.focusSettingsRowLocked(catalogSourceRowPrefix + id)
	a.settingsStatus = "Added " + label
	a.status = a.settingsStatus
	a.refreshSettingsUpdatesLocked(true)
}

func (a *App) clearCatalogSourceDraftLocked() {
	a.catalogSourceDraftLabel = ""
	a.catalogSourceDraftURL = ""
}

func nextCatalogSourceID(label string, existing []CatalogSourceInfo) string {
	var b strings.Builder
	prevDot := false
	for _, r := range strings.ToLower(strings.TrimSpace(label)) {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			prevDot = false
		case r == '.' || r == '-' || r == '_' || r == ' ':
			if b.Len() > 0 && !prevDot {
				if r == ' ' {
					b.WriteByte('-')
				} else {
					b.WriteRune(r)
				}
				prevDot = true
			}
		}
		if b.Len() >= 48 {
			break
		}
	}
	base := strings.Trim(b.String(), ".-_")
	if base == "" || base == "org.fes.official" {
		base = "custom"
	}
	used := make(map[string]struct{}, len(existing)+1)
	used["org.fes.official"] = struct{}{}
	for _, src := range existing {
		used[strings.ToLower(strings.TrimSpace(src.ID))] = struct{}{}
	}
	if _, ok := used[base]; !ok {
		return base
	}
	for n := 2; ; n++ {
		cand := fmt.Sprintf("%s-%d", base, n)
		if _, ok := used[cand]; !ok {
			return cand
		}
	}
}
