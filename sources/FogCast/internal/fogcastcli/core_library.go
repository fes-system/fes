package fogcastcli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/atarist"
	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/protocol"
)

// coreRemoveAdmissionError identifies only the two expected removal guards.
// Its public copy is chosen locally; it never exposes a remote message.
type coreRemoveAdmissionError struct{ code protocol.ErrorCode }

func (e *coreRemoveAdmissionError) Error() string { return "core entry removal blocked" }

func coreLibraryCommand(name string) bool {
	switch name {
	case "video-parts", "video-part-install", "video-profile", "core-video", "core-media-capabilities", "core-media-install", "core-hard-disk-install", "core-cd-install", "core-disk-geometry", "core-media-select", "core-media-name", "core-disk-set", "core-settings", "core-progress", "core-settings-set", "core-install", "core-list", "core-check", "core-entry", "core-select", "core-remove", "create-blank-st-disk", "shelf", "shelf-new", "shelf-copy", "shelf-revert", "shelf-rename", "shelf-delete":
		return true
	}
	return false
}

func runCoreLibraryCommand(ctx context.Context, origin string, args []string) (result commandResult) {
	method, path := http.MethodGet, "/api/v1/core-packages"
	var data []byte
	contentType := "application/json"
	expectedID := ""
	var expectedInspection *corepackage.Inspection
	expectedMediaID := ""
	var mediaSnapshot *coreMediaSnapshot
	timeout := 2 * time.Minute
	var expectedGeometry *diskGeometryCommand
	var expectedVideoPart *catalog.CoreVideoPart
	expectedVideoProfile := ""
	var blankDisk *blankAtariStCommand
	var removedGameID string
	switch args[0] {
	case "video-parts":
		path = "/api/v1/library/video-parts"
	case "video-part-install":
		if !catalog.ValidVideoProfile(args[1]) {
			return commandResult{err: &protocol.APIError{Code: protocol.CodeBadRequest, Message: "choose direct or scanlines explicitly"}, exit: 1}
		}
		snapshot, asset, err := snapshotVideoPart(args[2])
		if err != nil {
			return commandResult{err: err, exit: 1}
		}
		method, path, data, contentType = http.MethodPost, "/api/v1/library/video-parts/"+args[1], snapshot, "application/octet-stream"
		expectedVideoPart = &catalog.CoreVideoPart{PartID: asset.ID, PackageID: asset.Manifest.ShellPackageID, Profile: args[1]}
	case "video-profile":
		path = "/api/v1/library/settings"
		if len(args) == 2 {
			if !catalog.ValidVideoProfile(args[1]) {
				return commandResult{err: &protocol.APIError{Code: protocol.CodeBadRequest, Message: "choose direct or scanlines explicitly"}, exit: 1}
			}
			method, expectedVideoProfile = http.MethodPatch, args[1]
			data, _ = json.Marshal(map[string]string{"video_profile": args[1]})
		}
	case "core-video":
		if protocol.ValidateGameID(args[1]) != nil {
			return commandResult{err: &protocol.APIError{Code: protocol.CodeBadRequest, Message: "game ID is invalid"}, exit: 1}
		}
		path = "/api/v1/library/core-entries/" + url.PathEscape(args[1]) + "/video"
	case "core-media-capabilities":
		if protocol.ValidateDigest(args[1]) != nil {
			return commandResult{err: &protocol.APIError{Code: protocol.CodeBadRequest, Message: "package ID is invalid"}, exit: 1}
		}
		path += "/" + url.PathEscape(args[1]) + "/media-capabilities"
	case "core-media-install", "core-hard-disk-install", "core-cd-install":
		snapshotFile := snapshotCoreMedia
		if args[0] == "core-hard-disk-install" {
			snapshotFile = snapshotHardDisk
		} else if args[0] == "core-cd-install" {
			snapshotFile = snapshotCd
		}
		snapshot, err := snapshotFile(ctx, args[1])
		if err != nil {
			return commandResult{err: err, exit: 1}
		}
		defer func() {
			if err := snapshot.Close(); err != nil {
				result.err = errors.Join(result.err, err)
				result.exit = 1
			}
		}()
		mediaSnapshot = snapshot
		method, path, contentType = http.MethodPost, "/api/v1/core-media", "application/octet-stream"
		expectedMediaID = snapshot.mediaID
		if args[0] == "core-hard-disk-install" {
			// The host gives a hard-disk import its own budget for slow links.
			path, timeout = "/api/v1/core-media/hard-disk", fogcast.HardDiskImportBudget(snapshot.size)+30*time.Second
		} else if args[0] == "core-cd-install" {
			path, timeout = "/api/v1/core-media/cd", fogcast.CdImportBudget(snapshot.size)+30*time.Second
		}
	case "core-disk-geometry":
		parsed, err := parseDiskGeometryCommand(args[1:])
		if err != nil {
			return commandResult{err: err, exit: 1}
		}
		expectedGeometry = &parsed
		method, path = http.MethodPut, "/api/v1/library/core-entries/"+url.PathEscape(parsed.GameID)+"/disk-geometry"
		data, _ = json.Marshal(map[string]any{"expected_package_id": parsed.PackageID, "expected_media_id": parsed.MediaID, "geometry": parsed.Geometry})
	case "core-disk-set":
		unit := uint8(0)
		if len(args) == 7 {
			parsedUnit, err := parseMediaUnitArg(args[6])
			if err != nil {
				return commandResult{err: err, exit: 1}
			}
			unit = parsedUnit
		}
		expected, next := diskSetArg(args[4]), diskSetMediaArg(args[5])
		method, path = http.MethodPut, "/api/v1/library/core-entries/"+url.PathEscape(args[1])+"/media-set"
		data, _ = json.Marshal(map[string]any{"unit": unit, "expected_package_id": args[2], "expected_media_id": args[3], "expected_more_media": expected, "more_media": next})
	case "core-media-select":
		expected, next := args[3], args[4]
		if expected == "none" {
			expected = ""
		}
		if next == "none" {
			next = ""
		}
		unit := uint8(0)
		role := ""
		if len(args) == 6 {
			u, r, err := parseSlotRoleArg(args[5], next == "")
			if err != nil {
				return commandResult{err: err, exit: 1}
			}
			unit, role = u, r
		} else if next != "" {
			role = "blob"
		}
		method, path = http.MethodPut, "/api/v1/library/core-entries/"+url.PathEscape(args[1])+"/media"
		data, _ = json.Marshal(map[string]any{"unit": unit, "expected_package_id": args[2], "expected_media_id": expected, "media_role": role, "media_id": next})
	case "core-media-name":
		unit := uint8(0)
		if len(args) == 6 {
			parsedUnit, err := parseMediaUnitArg(args[5])
			if err != nil {
				return commandResult{err: err, exit: 1}
			}
			unit = parsedUnit
		}
		method, path = http.MethodPut, "/api/v1/library/core-entries/"+url.PathEscape(args[1])+"/media-name"
		data, _ = json.Marshal(map[string]any{"unit": unit, "expected_package_id": args[2], "media_id": args[3], "media_name": args[4]})
	case "core-settings", "core-progress", "core-settings-set":
		if protocol.ValidateGameID(args[1]) != nil {
			return commandResult{err: &protocol.APIError{Code: protocol.CodeBadRequest, Message: "game ID is invalid"}, exit: 1}
		}
		path = "/api/v1/library/core-entries/" + url.PathEscape(args[1]) + "/settings"
		if args[0] == "core-progress" {
			path = "/api/v1/library/core-entries/" + url.PathEscape(args[1]) + "/progress"
		}
		if args[0] == "core-settings-set" {
			speed, err := strconv.ParseUint(args[4], 10, 16)
			update := protocol.CoreSettingsUpdate{ExpectedPackageID: args[2], ExpectedRevision: args[3], PaddleSpeed: protocol.PaddleSpeed(speed)}
			if err != nil || !update.Valid() {
				return commandResult{err: &protocol.APIError{Code: protocol.CodeBadRequest, Message: "core settings require package ID, revision and speed 0, 1 or 2"}, exit: 1}
			}
			method = http.MethodPut
			data, _ = json.Marshal(update)
		}

	case "core-install":
		snapshot, err := snapshotCoreArchive(args[1])
		if err != nil {
			return commandResult{err: err, exit: 1}
		}
		method, data, contentType, expectedID = http.MethodPost, snapshot.data, "application/octet-stream", snapshot.inspection.PackageID
		expectedInspection = &snapshot.inspection
	case "core-check":
		method, path = http.MethodPost, path+"/"+url.PathEscape(args[1])+"/compatibility"
	case "core-entry":
		method, path = http.MethodPost, "/api/v1/library/core-entries"
		entry := map[string]any{"title": args[1], "package_id": args[2]}
		rest := args[3:]
		if n := len(rest); n > 0 && rest[n-1] == "firmware" {
			entry["firmware_required"] = true
			rest = rest[:n-1]
		}
		if len(rest)%2 != 0 {
			return commandResult{err: &protocol.APIError{Code: protocol.CodeBadRequest, Message: "core entry is title, package ID, optional media slot pairs, optional firmware"}, exit: 1}
		}
		if len(rest) == 2 && rest[0] == "cartridge" {
			entry["cartridge_media_id"] = rest[1]
		} else if len(rest) > 0 {
			media := make([]catalog.SlotMedia, 0, len(rest)/2)
			for i := 0; i < len(rest); i += 2 {
				u, r, err := parseSlotRoleArg(rest[i], false)
				if err != nil {
					return commandResult{err: err, exit: 1}
				}
				id, name, _ := strings.Cut(rest[i+1], "=")
				media = append(media, catalog.SlotMedia{Unit: u, Role: r, MediaID: id, Name: name})
			}
			entry["media"] = media
		}
		data, _ = json.Marshal(entry)
	case "core-select":
		method, path = http.MethodPut, "/api/v1/library/core-entries/"+url.PathEscape(args[1])
		data, _ = json.Marshal(map[string]string{"expected_package_id": args[2], "package_id": args[3]})
	case "core-remove":
		if protocol.ValidateGameID(args[1]) != nil {
			return commandResult{err: &protocol.APIError{Code: protocol.CodeBadRequest, Message: "game ID is invalid"}, exit: 1}
		}
		removedGameID = args[1]
		method, path = http.MethodDelete, "/api/v1/library/core-entries/"+url.PathEscape(removedGameID)
	case "create-blank-st-disk":
		parsed, err := parseBlankAtariSt(args[1:])
		if err != nil {
			return commandResult{err: err, exit: 1}
		}
		blankDisk = &parsed
		method, path = http.MethodPost, "/api/v1/library/atari-st-disks"
		data = parsed.payload()
	case "shelf":
		method, path = http.MethodGet, "/api/v1/library/disk-shelves/"+url.PathEscape(args[1])
	case "shelf-new":
		// ST takes an optional geometry. A C64 or PC/XT disk can also
		// copy that computer's starter disk.
		disk := map[string]any{"title": args[2], "package_id": args[3]}
		switch len(args) {
		case 5:
			if args[4] != "blank" && args[4] != "freedos" && args[4] != protocol.FieldNotes64 {
				return commandResult{err: &protocol.APIError{Code: protocol.CodeBadRequest, Message: "choose blank, field-notes-64 or freedos"}, exit: 1}
			}
			disk["contents"] = args[4]
		case 7:
			for i, field := range []string{"tracks", "heads", "sectors"} {
				count, err := strconv.Atoi(args[4+i])
				if err != nil || count < 1 {
					return commandResult{err: &protocol.APIError{Code: protocol.CodeBadRequest, Message: "new shelf disk is core ID, title, package ID, then tracks heads sectors or blank|field-notes-64|freedos"}, exit: 1}
				}
				disk[field] = count
			}
		}
		method, path = http.MethodPost, "/api/v1/library/disk-shelves/"+url.PathEscape(args[1])
		data, _ = json.Marshal(disk)
	case "shelf-copy", "shelf-revert", "shelf-rename", "shelf-delete":
		// A revision is the kept_revision shelf lists; "none" is a disk with
		// no saved changes.
		if protocol.ValidateGameID(args[2]) != nil {
			return commandResult{err: &protocol.APIError{Code: protocol.CodeBadRequest, Message: "game ID is invalid"}, exit: 1}
		}
		action := strings.TrimPrefix(args[0], "shelf-")
		request := map[string]string{}
		rest := args[3:]
		if action != "copy" {
			request["expected_revision"] = rest[0]
			if rest[0] == "none" {
				request["expected_revision"] = ""
			}
			rest = rest[1:]
		}
		if action == "copy" || action == "rename" {
			request["title"] = rest[0]
		}
		method, path = http.MethodPost, "/api/v1/library/disk-shelves/"+url.PathEscape(args[1])+"/"+url.PathEscape(args[2])+"/"+action
		data, _ = json.Marshal(request)
	}
	var requestBody io.Reader = bytes.NewReader(data)
	if mediaSnapshot != nil {
		requestBody = io.LimitReader(mediaSnapshot.file, mediaSnapshot.size)
	}
	request, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(origin, "/")+path, requestBody)
	if err != nil {
		return commandResult{err: err, exit: 1}
	}
	request.Header.Set("Accept", "application/json")
	if expectedVideoPart != nil {
		request.GetBody = nil
	}
	if mediaSnapshot != nil {
		request.ContentLength = mediaSnapshot.size
		// No GetBody: an ambiguous import must never be replayed.
	}
	if len(data) > 0 || mediaSnapshot != nil {
		request.Header.Set("Content-Type", contentType)
	}
	client := &http.Client{Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("redirects are not accepted") }}
	response, err := client.Do(request)
	if err != nil {
		if expectedVideoPart != nil || expectedVideoProfile != "" {
			return commandResult{err: &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Phase: "video-change-outcome"}, exit: 1}
		}
		return commandResult{err: &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "running FogCast host API is unavailable"}, exit: 1}
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, (4<<20)+1))
	if err != nil || len(body) > 4<<20 || !json.Valid(body) {
		if expectedVideoPart != nil || expectedVideoProfile != "" {
			return commandResult{err: &protocol.APIError{Code: protocol.CodeInternal, Phase: "video-change-outcome"}, exit: 1}
		}
		return commandResult{err: &protocol.APIError{Code: protocol.CodeInternal, Message: "invalid package library response"}, exit: 1}
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		var envelope protocol.ErrorEnvelope
		if json.Unmarshal(body, &envelope) == nil && envelope.Error.Code != "" {
			if removedGameID != "" && ((response.StatusCode == http.StatusConflict && envelope.Error.Code == protocol.CodeBusy) ||
				(response.StatusCode == http.StatusServiceUnavailable && envelope.Error.Code == protocol.CodeMiSTerUnavailable)) {
				return commandResult{err: &coreRemoveAdmissionError{code: envelope.Error.Code}, exit: 1}
			}
			if removedGameID != "" {
				// Do not let an unrelated remote phase select a different
				// command's user-facing advice.
				envelope.Error.Phase = ""
			}
			return commandResult{err: hostAPIError(&envelope.Error), exit: 1}
		}
		return commandResult{err: &protocol.APIError{Code: protocol.CodeInternal, Message: "package library request failed"}, exit: 1}
	}
	if expectedID != "" {
		var result corepackage.Inspection
		if json.Unmarshal(body, &result) != nil || expectedInspection == nil || result.PackageID != expectedID || !reflect.DeepEqual(result, *expectedInspection) {
			return commandResult{err: &protocol.APIError{Code: protocol.CodeInternal, Message: "installed package response differs from imported archive"}, exit: 1}
		}
	}
	if expectedVideoPart != nil {
		var imported catalog.CoreVideoPart
		if json.Unmarshal(body, &imported) != nil || imported != *expectedVideoPart {
			return commandResult{err: &protocol.APIError{Code: protocol.CodeInternal, Phase: "video-change-outcome"}, exit: 1}
		}
	}
	if expectedVideoProfile != "" {
		var settings struct {
			VideoProfile string `json:"video_profile"`
		}
		if json.Unmarshal(body, &settings) != nil || settings.VideoProfile != expectedVideoProfile {
			return commandResult{err: &protocol.APIError{Code: protocol.CodeInternal, Phase: "video-change-outcome"}, exit: 1}
		}
	}
	if expectedGeometry != nil {
		if err := expectedGeometry.matches(body); err != nil {
			return commandResult{err: err, exit: 1}
		}
	}
	if blankDisk != nil {
		if err := blankDisk.matches(body); err != nil {
			return commandResult{err: err, exit: 1}
		}
	}
	if expectedMediaID != "" {
		var result struct {
			MediaID string `json:"media_id"`
			Size    int64  `json:"size"`
		}
		installed := json.Unmarshal(body, &result) == nil
		if mediaSnapshot.isIPF() {
			// The host stores the raw tracks or sectors that it makes from the file.
			installed = installed && protocol.ValidateDigest(result.MediaID) == nil &&
				(result.Size == protocol.TrackImageBytes || protocol.AdmitAtariStFloppySize(result.Size))
		} else {
			installed = installed && result.MediaID == expectedMediaID && result.Size == mediaSnapshot.size
		}
		if !installed {
			return commandResult{err: &protocol.APIError{Code: protocol.CodeInternal, Message: "installed media response differs from imported bytes"}, exit: 1}
		}
	}
	if removedGameID != "" {
		var result struct {
			GameID string `json:"game_id"`
		}
		if json.Unmarshal(body, &result) != nil || result.GameID != removedGameID {
			return commandResult{err: &protocol.APIError{Code: protocol.CodeInternal, Message: "removed entry response has a different game ID"}, exit: 1}
		}
	}
	value := json.RawMessage(body)
	return commandResult{jsonValue: value, human: func(output io.Writer) error {
		var pretty bytes.Buffer
		if err := json.Indent(&pretty, body, "", "  "); err != nil {
			return err
		}
		pretty.WriteByte('\n')
		_, err := output.Write(pretty.Bytes())
		return err
	}}
}

// diskGeometryCommand overrides a pc386 entry's hard-disk geometry, or with
// a nil Geometry restores the one its partition table implies.
type diskGeometryCommand struct {
	GameID, PackageID, MediaID string
	Geometry                   *protocol.DiskGeometry
}

func parseDiskGeometryCommand(args []string) (diskGeometryCommand, error) {
	bad := &protocol.APIError{Code: protocol.CodeBadRequest, Phase: "request",
		Message: "disk geometry is game ID, expected package ID, expected hard-disk media ID, and cylinders/heads/sectors or infer"}
	if len(args) != 4 || protocol.ValidateGameID(args[0]) != nil || protocol.ValidateDigest(args[1]) != nil || protocol.ValidateDigest(args[2]) != nil {
		return diskGeometryCommand{}, bad
	}
	cmd := diskGeometryCommand{GameID: args[0], PackageID: args[1], MediaID: args[2]}
	if args[3] != "infer" {
		geometry, ok := protocol.ParseDiskGeometry(args[3])
		if !ok {
			return diskGeometryCommand{}, bad
		}
		// A translation is DE25-only and selects that target's larger disk
		// ceiling. Untranslated geometry keeps the legacy DE10 limit.
		maxBytes := protocol.AtaDiskMaxBytes
		if geometry.Translation != protocol.AtaDiskTranslationNone {
			maxBytes = protocol.AtaDiskLargeMaxBytes
		}
		if !geometry.ValidFor(maxBytes, maxBytes) {
			return diskGeometryCommand{}, bad
		}
		cmd.Geometry = &geometry
	}
	return cmd, nil
}

// matches checks the host stored exactly the requested geometry.
func (cmd diskGeometryCommand) matches(body []byte) error {
	var entry struct {
		GameID       string                 `json:"game_id"`
		PackageID    string                 `json:"package_id"`
		Media        []catalog.SlotMedia    `json:"media"`
		DiskGeometry *protocol.DiskGeometry `json:"disk_geometry"`
	}
	if json.Unmarshal(body, &entry) != nil || entry.GameID != cmd.GameID || entry.PackageID != cmd.PackageID || !reflect.DeepEqual(entry.DiskGeometry, cmd.Geometry) {
		return &protocol.APIError{Code: protocol.CodeInternal, Message: "disk geometry response differs from the request"}
	}
	var unit0 *catalog.SlotMedia
	for i := range entry.Media {
		if entry.Media[i].Unit == protocol.AtaDiskUnit {
			unit0 = &entry.Media[i]
			break
		}
	}
	if unit0 == nil || unit0.MediaID != cmd.MediaID || unit0.Role != protocol.HardDiskRole {
		return &protocol.APIError{Code: protocol.CodeInternal, Message: "disk geometry response differs from the request"}
	}
	return nil
}

type blankAtariStCommand struct {
	Name, GameID, PackageID, ExpectedMedia string
	Tracks, Heads, Sectors                 int
	Bind                                   bool
}

func parseBlankAtariSt(args []string) (blankAtariStCommand, error) {
	bad := &protocol.APIError{Code: protocol.CodeBadRequest, Message: "blank ST disk is a name, optional tracks heads sectors, and optional bind game package expected-media", Phase: "request"}
	if len(args) == 0 {
		return blankAtariStCommand{}, bad
	}
	cmd := blankAtariStCommand{Name: args[0]}
	rest := args[1:]
	if len(rest) >= 3 && rest[0] != "bind" {
		tracks, err1 := strconv.Atoi(rest[0])
		heads, err2 := strconv.Atoi(rest[1])
		sectors, err3 := strconv.Atoi(rest[2])
		if err1 != nil || err2 != nil || err3 != nil {
			return blankAtariStCommand{}, bad
		}
		cmd.Tracks, cmd.Heads, cmd.Sectors = tracks, heads, sectors
		rest = rest[3:]
	}
	if _, ok := atarist.Geometry(cmd.Tracks, cmd.Heads, cmd.Sectors); !ok {
		return blankAtariStCommand{}, bad
	}
	if len(rest) == 0 {
		return cmd, nil
	}
	if len(rest) != 4 || rest[0] != "bind" {
		return blankAtariStCommand{}, bad
	}
	expected := rest[3]
	if expected == "none" {
		expected = ""
	}
	if protocol.ValidateGameID(rest[1]) != nil || protocol.ValidateDigest(rest[2]) != nil || (expected != "" && protocol.ValidateDigest(expected) != nil) {
		return blankAtariStCommand{}, bad
	}
	cmd.Bind, cmd.GameID, cmd.PackageID, cmd.ExpectedMedia = true, rest[1], rest[2], expected
	return cmd, nil
}

func (cmd blankAtariStCommand) payload() []byte {
	geometry, _ := atarist.Geometry(cmd.Tracks, cmd.Heads, cmd.Sectors)
	body := map[string]any{"name": cmd.Name, "tracks": geometry.Tracks, "heads": geometry.Heads, "sectors": geometry.Sectors}
	if cmd.Bind {
		body["bind"] = true
		body["game_id"] = cmd.GameID
		body["expected_package_id"] = cmd.PackageID
		body["expected_media_id"] = cmd.ExpectedMedia
	}
	data, _ := json.Marshal(body)
	return data
}

func (cmd blankAtariStCommand) matches(body []byte) error {
	geometry, _ := atarist.Geometry(cmd.Tracks, cmd.Heads, cmd.Sectors)
	var result struct {
		MediaID string `json:"media_id"`
		Size    int64  `json:"size"`
		Name    string `json:"name"`
		Tracks  int    `json:"tracks"`
		Heads   int    `json:"heads"`
		Sectors int    `json:"sectors"`
		Entry   *struct {
			GameID    string              `json:"game_id"`
			PackageID string              `json:"package_id"`
			Media     []catalog.SlotMedia `json:"media"`
		} `json:"entry"`
	}
	want := int64(geometry.Tracks) * int64(geometry.Heads) * int64(geometry.Sectors) * 512
	if json.Unmarshal(body, &result) != nil || protocol.ValidateDigest(result.MediaID) != nil || result.Size != want || result.Tracks != geometry.Tracks || result.Heads != geometry.Heads || result.Sectors != geometry.Sectors || result.Name == "" {
		return &protocol.APIError{Code: protocol.CodeInternal, Message: "blank ST disk response does not match the request"}
	}
	if cmd.Bind {
		var unit0 *catalog.SlotMedia
		if result.Entry != nil {
			for i := range result.Entry.Media {
				if result.Entry.Media[i].Unit == protocol.AtariStFloppyUnit {
					unit0 = &result.Entry.Media[i]
					break
				}
			}
		}
		if result.Entry == nil || result.Entry.GameID != cmd.GameID || result.Entry.PackageID != cmd.PackageID || unit0 == nil || unit0.Role != protocol.DiskRole || unit0.MediaID != result.MediaID {
			return &protocol.APIError{Code: protocol.CodeInternal, Message: "blank ST disk response does not match the request"}
		}
	} else if result.Entry != nil {
		return &protocol.APIError{Code: protocol.CodeInternal, Message: "blank ST disk response does not match the request"}
	}
	return nil
}

func parseMediaUnitArg(s string) (uint8, error) {
	v, err := strconv.ParseUint(s, 10, 8)
	if err != nil || !protocol.ValidMediaUnit(uint8(v)) {
		return 0, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "media unit must be 0..7"}
	}
	return uint8(v), nil
}

func parseSlotRoleArg(spec string, allowEmpty bool) (uint8, string, error) {
	if unitStr, role, ok := strings.Cut(spec, ":"); ok {
		unit, err := parseMediaUnitArg(unitStr)
		if err != nil {
			return 0, "", err
		}
		if allowEmpty && (role == "" || role == "none") {
			return unit, "", nil
		}
		return unit, role, nil
	}
	if allowEmpty && (spec == "" || spec == "none") {
		return 0, "", nil
	}
	switch spec {
	case protocol.CDRole:
		return protocol.AtapiCdUnit, spec, nil
	case protocol.FloppyRole:
		return protocol.PcFloppyUnitA, spec, nil
	default:
		return 0, spec, nil
	}
}

// diskSetMediaArg reads disks 2 to N as comma-separated MEDIA_ID=NAME pairs,
// or "none". NAME is the basename the disk was imported under.
func diskSetMediaArg(arg string) []map[string]string {
	out := []map[string]string{}
	if arg == "none" {
		return out
	}
	for _, item := range strings.Split(arg, ",") {
		id, name, _ := strings.Cut(item, "=")
		out = append(out, map[string]string{"media_id": id, "media_name": name})
	}
	return out
}

// diskSetArg reads the set last read as comma-separated media IDs, or "none".
func diskSetArg(arg string) []string {
	if arg == "none" {
		return []string{}
	}
	return strings.Split(arg, ",")
}
