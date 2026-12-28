package tenfoot

import (
	"image"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/ui/rooms"
	"github.com/fes-system/fes/sources/software/ui/shared"
)

const detailMetaGap = 12

// layoutDetailMeta gives attribution its own reserved width so fitLabel cannot
// clip provenance off a shared facts line.
func layoutDetailMeta(d shared.FocusDetail, x, maxWidth, sizePx int) (facts string, factsX, factsW int, attr string, attrX, attrW int) {
	facts = d.MetaFacts()
	attr = strings.TrimSpace(d.Attribution)
	if maxWidth < 1 {
		return facts, x, 0, attr, x, 0
	}
	if attr == "" {
		return facts, x, maxWidth, "", x, 0
	}
	attrW = measureLabel(attr, sizePx)
	if attrW < 1 || attrW > maxWidth {
		attrW = maxWidth
	}
	if facts == "" || attrW+detailMetaGap >= maxWidth {
		return "", x, 0, attr, x, maxWidth
	}
	factsW = maxWidth - attrW - detailMetaGap
	return facts, x, factsW, attr, x + factsW + detailMetaGap, attrW
}

// Snapshot copies renderer-facing state. Visible labels project prepared
// names while drawing. Cover images are shared; the cover map is copied.
func (a *App) Snapshot() Snapshot {
	a.mu.Lock()
	defer a.mu.Unlock()
	covers := make(map[string]*image.RGBA, len(a.covers))
	for id, slot := range a.covers {
		if slot != nil && slot.image != nil {
			covers[id] = slot.image
		}
	}
	status := a.status
	session := a.sessionSnapshotLocked()
	var memoryNotice string
	if a.session.NoticeCode == protocol.CodeDreamcastMemoryFault {
		memoryNotice = protocol.DreamcastMemoryNotice(protocol.State(a.session.State))
	}
	if a.setupRoomOpenLocked() && status == setupBlockedStatus && !a.setupSessionBusyLocked() {
		// The block is over: a notice it deferred, else the room's own line.
		status = a.setup.deferredNotice
		if status == "" {
			status = a.room.Title()
		}
		a.status = status
		a.setup.deferredNotice = ""
	}
	if a.setupRoomOpenLocked() && status == setupBlockedStatus && a.setupSessionBusyLocked() {
		// Preserve the setup action's reason while a launch status is present.
		status = setupBlockedStatus
	} else if a.tapePickerOpen && strings.TrimSpace(a.tapePickerStatus) != "" {
		status = a.tapePickerStatus
	} else if line := a.stopStatusLocked(); line != "" {
		status = line
	} else if a.retryStopLock && strings.TrimSpace(a.retryStopHint) != "" {
		status = a.retryStopHint
	} else if memoryNotice != "" {
		status = memoryNotice
		session.Notice = memoryNotice
	} else if a.inputBusy && strings.TrimSpace(a.inputMessage) != "" {
		status = a.inputMessage
	} else if a.developmentLoadingLocked() && strings.TrimSpace(a.devLoadMessage) != "" {
		status = a.devLoadMessage
	} else if (a.devLoadPhase == "error" || a.devLoadPhase == "host") && a.session.State != "active" && strings.TrimSpace(a.devLoadMessage) != "" {
		status = a.devLoadMessage
	} else if a.launch.Phase != "idle" && a.launch.Phase != "ok" && a.launch.Message != "" {
		status = a.launch.Message
	} else if line := a.nowPlayingStatusLocked(); line != "" {
		status = line
	} else if a.session.State == "active" && strings.HasPrefix(strings.TrimSpace(a.status), "Tape ") {
		status = strings.TrimSpace(a.status)
	} else if a.launch.Phase == "ok" && a.launch.Message != "" {
		status = a.launch.Message
	} else if line := strings.TrimSpace(a.inputMessage); line != "" {
		status = line
	}
	if a.kitLocalKeyboardUnavailableLocked() {
		if status != "" {
			status = kitLocalKeyboardUnavailableStatus + " · " + status
		} else {
			status = kitLocalKeyboardUnavailableStatus
		}
	}
	health := a.healthSnapshotLocked()
	if health.Line != "" && (status == "" || status == "connecting to host API") {
		status = health.Line
	}
	snap := Snapshot{
		Screen:              a.screen,
		Status:              status,
		Covers:              covers,
		Launch:              a.launch,
		Gamepads:            a.gamepads,
		Keyboards:           a.keyboards,
		Mice:                a.mice,
		Affinity:            a.affinity.current.Kind,
		AffinityID:          a.affinity.current.ID,
		Prompts:             a.affinityPromptsLocked(),
		FocusDetail:         a.focusDetailLocked(),
		DetailPlay:          a.detailPlayLocked(),
		KitPlay:             a.kitPlayStateLocked(),
		Controllers:         a.controllersSnapshotLocked(),
		Session:             session,
		GPUParked:           a.gpuParked,
		Surround:            a.surroundSnapshotLocked(),
		GuestKeyboard:       a.guestKeyboard,
		Attract:             a.attractSnapshotLocked(),
		SafeAreaPct:         a.safeAreaPct,
		Settings:            a.settingsSnapshotLocked(),
		OSK:                 a.oskSnapshotLocked(),
		Health:              health,
		KitLease:            a.kitLeaseSnapshotLocked(),
		Detail:              a.detailSnapshotLocked(),
		Screenshots:         a.screenshotImagesLocked(),
		Preview:             a.previewSnapshotLocked(),
		Theme:               a.theme.Complete(),
		DebugHUD:            a.debugHUDSnapshotLocked(),
		Console:             a.consoleSnapshotLocked(),
		Room:                a.roomSnapshotLocked(true),
		Storage:             a.driveSettingsSnapshotLocked(),
		CoreLibrary:         a.coreLibrarySnapshotLocked(),
		FirmwarePicker:      a.firmwarePickerSnapshotLocked(),
		FirmwareCard:        a.firmwareCardSnapshotLocked(),
		TapePicker:          a.tapePickerSnapshotLocked(),
		ReducedMotion:       a.reducedMotion,
		MenuSounds:          a.menuSounds,
		sessionObservation:  a.sessionObservation,
		displayFrameRequest: a.pendingDisplayFrameLocked(),
		HostPresentsPaused:  a.hostPresentsPaused || (a.kitHost && (a.session.State == "launching" || a.session.State == "stopping" || (a.session.State == "active" && !a.sessionDisplayLocked().Visible))),
		HostLateAdopt:       (a.kitHost && (a.hostAwaitStatus || a.session.State == "active" || a.session.State == "launching" || a.session.State == "stopping")),
	}
	a.programmingSnapshotLocked(&snap, time.Now())
	return snap
}

func (a *App) oskSnapshotLocked() shared.OSKSnapshot {
	if a.settingsOSKOpenLocked() {
		snap := a.settingsOSKField.Snapshot()
		snap.Open = true
		switch a.settingsOSKKind {
		case settingsOSKDriveField:
			snap.Prompt = "SMB " + a.driveSettings.Status
			if a.driveSettings.Status == "password" {
				snap.Masked = true
				snap.Buffer = shared.MaskSecret(a.settingsOSKField.Buffer)
			}
		case settingsOSKLibraryPath:
			snap.Prompt = "Library path"
		case settingsOSKFamilyFolder:
			if label := a.settingsFolderLabelLocked(a.settingsFamilyOSKSystem); label != "" {
				snap.Prompt = label + " games folder"
			} else {
				snap.Prompt = "Games folder path"
			}
		case settingsOSKTargetName:
			snap.Prompt = "Target name"
		case settingsOSKKitName:
			snap.Prompt = "FES name"
			if fallback := kitDefaultName(); fallback != "" {
				snap.Prompt = "FES name (empty for " + fallback + ")"
			}
		case settingsOSKTargetAddress:
			snap.Prompt = "Target address"
		case settingsOSKNetAddress:
			snap.Prompt = "IP address (192.168.1.50/24)"
		case settingsOSKNetGateway:
			snap.Prompt = "Gateway (your router, 192.168.1.1)"
		case settingsOSKNetDNS:
			snap.Prompt = "DNS server (empty for the gateway)"
		case settingsOSKTargetAgent:
			snap.Prompt = "Agent password"
			snap.Masked = true
			snap.Buffer = shared.MaskSecret(a.settingsOSKField.Buffer)
		case settingsOSKDevelopmentPath:
			snap.Prompt = "DIAGNOSTIC RBF path"
		case settingsOSKCoreTitle:
			snap.Prompt = "Game title"
		case settingsOSKShelfName:
			snap.Prompt = "Disk name"
		case settingsOSKCorePath:
			snap.Prompt = "ROM or media path"
		case settingsOSKFirmwarePath:
			snap.Prompt = "Firmware ROM path"
		case settingsOSKTapePath:
			snap.Prompt = "Media path"
		case settingsOSKCatalogSourceLabel:
			snap.Prompt = "Catalog source name"
		case settingsOSKCatalogSourceURL:
			snap.Prompt = "Catalog source URL"
		case settingsOSKCatalogSourceKey:
			snap.Prompt = "Ed25519 public key (64 hex)"
		}
		return a.withOSKHintLocked(snap)
	}
	return shared.OSKSnapshot{}
}

func (a *App) withOSKHintLocked(snap shared.OSKSnapshot) shared.OSKSnapshot {
	snap.Hint = oskHintFor(a.affinity.current.Kind, snap.Page)
	return snap
}

func (a *App) browseHoldEnabled() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.browseHoldEnabledLocked()
}

func (a *App) browseHoldEnabledLocked() bool {
	if a.coreLibrary.Open || a.gpuParked || a.stopPhase == "stopping" || a.launch.Phase == "launching" || a.retryStopLock || a.developmentLoadingLocked() {
		return false
	}
	switch a.session.State {
	case "active", "launching":
		return false
	default:
		return true
	}
}

// ChromeLine is the header label: now-playing while a session is active, otherwise browse chrome.
func (s Snapshot) ChromeLine() string {
	line := s.chromeBody()
	if health := strings.TrimSpace(s.Health.Line); health != "" && !strings.Contains(line, health) {
		line = health + "  ·  " + line
	}
	if lease := strings.TrimSpace(s.KitLease.Line); lease != "" && !strings.Contains(line, lease) {
		line = line + "  ·  " + lease
	}
	return line
}

func (s Snapshot) chromeBody() string {
	if s.GPUParked || s.Session.State == "active" {
		line := s.NowPlayingLine()
		if strings.TrimSpace(s.Status) != "" && s.Status != line && s.Status != s.Health.Line {
			return line + "  ·  " + s.Status
		}
		return line
	}
	return s.Status
}

// NowPlayingLine is the compact active-session chrome.
func (s Snapshot) NowPlayingLine() string {
	if s.Session.Diagnostic {
		return diagnosticNowPlayingLine(s.Session)
	}
	heading := nowPlayingHeading(s)
	parts := make([]string, 0, 6)
	parts = append(parts, heading)
	title := strings.TrimSpace(s.Session.Title)
	if title == "" {
		title = strings.TrimSpace(s.Session.GameID)
	}
	if title != "" {
		parts = append(parts, title)
	}
	if chrome := strings.TrimSpace(s.Session.Chrome); chrome != "" {
		parts = append(parts, chrome)
	} else if state := strings.TrimSpace(s.Session.State); state != "" {
		parts = append(parts, state)
	}
	if exec := strings.TrimSpace(s.Session.Execution); exec != "" {
		parts = append(parts, exec)
	}
	if media := strings.TrimSpace(s.Session.Media); media != "" {
		parts = append(parts, "media "+media)
	}
	if input := strings.TrimSpace(s.Session.InputState); input != "" {
		parts = append(parts, "input "+input)
	}
	if hint := strings.TrimSpace(s.Session.InputHint); hint != "" {
		parts = append(parts, hint)
	}
	if s.Session.Stopping && strings.TrimSpace(s.Session.Chrome) != sessionChromeStopping {
		parts = append(parts, "stopping")
	}
	if s.Session.RetryStop {
		hint := strings.TrimSpace(s.Session.RetryHint)
		if hint == "" {
			hint = "retry Stop"
		}
		parts = append(parts, hint)
	}
	return strings.Join(parts, "  ·  ")
}

const (
	nowPlayingHeadingPlay = "Now playing"
	nowPlayingHeadingSave = "Save failed"
	nowPlayingHeadingStop = "Stop failed"
)

// nowPlayingHeading is the living-room label for the parked session surface.
// A failed save must not read as Now playing or Completed.
func nowPlayingHeading(s Snapshot) string {
	if s.Session.Diagnostic {
		return diagnosticLabel
	}
	if s.Session.RetryStop || strings.TrimSpace(s.Session.Chrome) == sessionChromeFailed {
		if sessionSaveFailedVisible(s) {
			return nowPlayingHeadingSave
		}
		return nowPlayingHeadingStop
	}
	return nowPlayingHeadingPlay
}

func sessionSaveFailedVisible(s Snapshot) bool {
	blob := strings.ToLower(strings.Join([]string{
		s.Session.RetryCode,
		s.Session.RetryHint,
		s.Status,
		s.Session.Progress,
	}, " "))
	return strings.Contains(blob, "save_failed") ||
		strings.Contains(blob, "save could not") ||
		strings.Contains(blob, "save fail")
}

// detailPlayLocked classifies the title Details describes: the chosen
// edition when Details shows one, otherwise the room's own destination.
func (a *App) detailPlayLocked() rooms.Destination {
	var game hostclient.Game
	switch {
	case a.room != nil && strings.TrimSpace(a.roomDetail.ID) != "":
		// Details for one chosen edition describes that edition.
		game = a.roomDetail
		d := a.gamePlayDestinationLocked(game)
		if a.canSetUpNDSLocked() && !a.pairedKitStatusUnavailableLocked() && !a.foreignKitLeaseLocked() {
			d.Availability = rooms.AvailNeedsChoice
			d.Status = "Set up Nintendo DS"
			d.Action = "Choose an installed core and the card's save size."
		}
		if a.session.State == "active" && a.roomDuringPlay && a.room.ID() == colecoArcadeRoomID && a.colecoSessionLocked() && d.Confirm() == rooms.ConfirmLaunch {
			d.Status = colecoRunningDestinationStatus
			d.Action = colecoRunningDestinationAction
		}
		return d
	case a.room != nil:
		return a.roomDestinationLocked()
	}
	return rooms.Destination{}
}

// gamePlayDestinationLocked classifies one title as Confirm will treat it.
func (a *App) gamePlayDestinationLocked(game hostclient.Game) rooms.Destination {
	return classifyLibraryGame(game, a.kitPlayStateLocked())
}

// kitPlayStateLocked is the kit state every Library classification shares.
func (a *App) kitPlayStateLocked() kitPlayState {
	paired := a.client != nil && a.client.paired
	return kitPlayState{
		Paired:  paired,
		Unknown: paired && a.pairedKitStatusUnavailableLocked(),
		Foreign: a.foreignKitLeaseLocked(),
	}
}

func (a *App) focusDetailLocked() shared.FocusDetail {
	if a.room != nil && strings.TrimSpace(a.roomDetail.ID) != "" {
		return a.detailForGameLocked(a.roomDetail)
	}
	return shared.FocusDetail{}
}

func (a *App) detailForGameLocked(game hostclient.Game) shared.FocusDetail {
	detail := shared.FocusDetail{
		Title:    game.Title,
		Platform: a.platformLabelLocked(game.System),
		Year:     strings.TrimSpace(game.Year),
		Genre:    strings.TrimSpace(game.Genre),
		Favorite: game.Favorite,
	}
	if cached, ok := a.details[game.ID]; ok {
		if strings.TrimSpace(cached.Year) != "" {
			detail.Year = cached.Year
		}
		if strings.TrimSpace(cached.Genre) != "" {
			detail.Genre = cached.Genre
		}
		detail.Summary = strings.TrimSpace(cached.Summary)
		detail.Studio = strings.TrimSpace(cached.Studio)
		detail.Players = strings.TrimSpace(cached.Players)
		detail.Attribution = strings.TrimSpace(cached.Attribution)
		if len(cached.ScreenshotIDs) > 0 {
			detail.ScreenshotIDs = append([]string(nil), cached.ScreenshotIDs...)
		}
	}
	if ids := a.shotIDs[game.ID]; len(ids) > 0 {
		detail.ScreenshotIDs = append([]string(nil), ids...)
	}
	return detail
}

func (a *App) platformLabelLocked(system string) string {
	system = strings.TrimSpace(system)
	return system
}

func wrapWords(text string, maxChars, maxLines int) []string {
	text = strings.TrimSpace(text)
	if text == "" || maxChars < 1 || maxLines < 1 {
		return nil
	}
	words := strings.Fields(text)
	lines := make([]string, 0, maxLines)
	var cur string
	flush := func() bool {
		if cur == "" {
			return len(lines) >= maxLines
		}
		lines = append(lines, cur)
		cur = ""
		return len(lines) >= maxLines
	}
	for _, word := range words {
		if len([]rune(word)) > maxChars {
			word = string([]rune(word)[:maxChars])
		}
		next := word
		if cur != "" {
			next = cur + " " + word
		}
		if len([]rune(next)) <= maxChars {
			cur = next
			continue
		}
		if flush() {
			return lines
		}
		cur = word
	}
	flush()
	return lines
}
