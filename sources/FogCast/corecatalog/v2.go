package corecatalog

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/fes-system/fes/sources/software/coreoptions"
	"github.com/fes-system/fes/sources/software/corepackage"
)

const (
	SchemaVersionV2 = 2
	MaxIndexV2Size  = 4 << 20
)

type CoreClass string

const (
	ClassComputer CoreClass = "computer"
	ClassConsole  CoreClass = "console"
	ClassHandheld CoreClass = "handheld"
	ClassArcade   CoreClass = "arcade"
	ClassUtility  CoreClass = "utility"
)

type CoreOrigin string

const (
	OriginFESNative CoreOrigin = "fes-native"
	OriginMiSTerRBF CoreOrigin = "mister-rbf"
	// OriginMiSTerPort is a MiSTer core's source fork built by the FES farm
	// against the DE25 MiSTer shell (ADR 0011). Its entry names the fork and
	// the upstream in source.
	OriginMiSTerPort CoreOrigin = "mister-port"
	OriginCommunity  CoreOrigin = "community"
)

type CoreStanding string

const (
	StandingTier1        CoreStanding = "tier1"
	StandingSupported    CoreStanding = "supported"
	StandingExperimental CoreStanding = "experimental"
	StandingDiagnostic   CoreStanding = "diagnostic"
)

// ReleaseScope is a core's place in the release plan. Launchers list v1 and
// v2 cores by default and held-back cores only under Show all cores. An
// entry without a scope is held back.
type ReleaseScope string

const (
	ReleaseV1       ReleaseScope = "v1"
	ReleaseV2       ReleaseScope = "v2"
	ReleaseHeldBack ReleaseScope = "held-back"
)

type ArtifactKind string

const (
	ArtifactFCore           ArtifactKind = "fcore"
	ArtifactMiSTerRBFRecipe ArtifactKind = "mister-rbf-recipe"
)

var (
	coreV2RE = regexp.MustCompile(`^(?:fes|mister|community)\.[a-z0-9][a-z0-9.-]{0,63}$`)
	identRE  = regexp.MustCompile(`^[a-z][a-z0-9_.-]{0,95}$`)
	semverRE = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-(?:0|[1-9][0-9]*|[0-9A-Za-z-]*[A-Za-z-][0-9A-Za-z-]*)(?:\.(?:0|[1-9][0-9]*|[0-9A-Za-z-]*[A-Za-z-][0-9A-Za-z-]*))*)?(?:\+[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?$`)
	hex40RE  = regexp.MustCompile(`^[0-9A-Fa-f]{40}$`)
	roomIDRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	// softwareContractRE is the kit software manifest's name rule.
	softwareContractRE = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._+-]{0,127}$`)
)

type IndexV2 struct {
	SchemaVersion int          `json:"schema_version"`
	PublisherID   string       `json:"publisher_id"`
	Channel       string       `json:"channel"`
	PublishedAt   string       `json:"published_at"`
	Cores         []CoreV2     `json:"cores"`
	Rooms         []RoomV2     `json:"rooms"`
	Themes        []ThemeV2    `json:"themes"`
	KitSoftware   []SoftwareV2 `json:"kit_software"`
	OSImages      []OSImageV2  `json:"os_images"`
	// Firmware is the firmware and disks the catalog serves for its cores
	// (ADR 0014). Left out when empty: a kit too old to read it refuses an
	// index that names it.
	Firmware []FirmwareV2 `json:"firmware,omitempty"`
	// StarterGames are free games a kit may install for a system, each with
	// its licence text. Left out when empty, as Firmware.
	StarterGames []StarterGameV2 `json:"starter_games,omitempty"`
}

type BlobRef struct {
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

type ABIContract struct {
	ID    string `json:"id"`
	Major int64  `json:"major"`
	Minor int64  `json:"minor"`
}

type InterfaceContract struct {
	ID    string `json:"id"`
	Major int64  `json:"major"`
	Minor int64  `json:"minor"`
}

type CompatibilityV2 struct {
	Platform           string              `json:"platform"`
	ProgrammingProfile string              `json:"programming_profile"`
	ABI                ABIContract         `json:"abi"`
	RequiredInterfaces []InterfaceContract `json:"required_interfaces"`
}

type MediaProfileV2 struct {
	Extensions       []string `json:"extensions"`
	RequiresMedia    bool     `json:"requires_media"`
	SystemMenuLabel  string   `json:"system_menu_label,omitempty"`
	SupportsSaves    bool     `json:"supports_saves"`
	FirmwareRequired []string `json:"firmware_required"`
	// FirmwareFile says, in words, the firmware file a user supplies when
	// FES cannot ship it (for example "a 16 KiB 48K ROM"). Empty when the
	// core needs none.
	FirmwareFile     string   `json:"firmware_file,omitempty"`
	SuggestedFolders []string `json:"suggested_folders"`
}

type ArtifactV2 struct {
	Kind ArtifactKind `json:"kind"`

	// Fields for kind == "fcore"
	URL        string                              `json:"url,omitempty"`
	SHA256     string                              `json:"sha256,omitempty"`
	Size       int64                               `json:"size,omitempty"`
	PackageID  string                              `json:"package_id,omitempty"`
	VideoParts []corepackage.FactoryVideoReference `json:"video_parts,omitempty"`

	// Fields for kind == "mister-rbf-recipe"
	UpstreamURL     string   `json:"upstream_url,omitempty"`
	MirrorURLs      []string `json:"mirror_urls,omitempty"`
	RBFSHA256       string   `json:"rbf_sha256,omitempty"`
	RBFSize         int64    `json:"rbf_size,omitempty"`
	TargetDevice    string   `json:"target_device,omitempty"`
	BuildRepository string   `json:"build_repository,omitempty"`
	BuildRevision   string   `json:"build_revision,omitempty"`
	Toolchain       string   `json:"toolchain,omitempty"`
}

type CoreV2 struct {
	CoreID        string          `json:"core_id"`
	System        string          `json:"system"`
	FamilyID      string          `json:"family_id"`
	Label         string          `json:"label"`
	Description   string          `json:"description,omitempty"`
	CoreClass     CoreClass       `json:"core_class"`
	SystemGroup   string          `json:"system_group,omitempty"`
	Origin        CoreOrigin      `json:"origin"`
	Standing      CoreStanding    `json:"standing"`
	ReleaseScope  ReleaseScope    `json:"release_scope,omitempty"`
	Version       string          `json:"version"`
	License       string          `json:"license"`
	Homepage      string          `json:"homepage,omitempty"`
	ReleaseNotes  string          `json:"release_notes,omitempty"`
	Icon          *BlobRef        `json:"icon,omitempty"`
	Compatibility CompatibilityV2 `json:"compatibility"`
	MediaProfile  MediaProfileV2  `json:"media_profile"`
	Artifact      ArtifactV2      `json:"artifact"`
	// Presentation is the launcher's machine copy for this core. Optional:
	// a launcher shows a core without it by label alone.
	Presentation *PresentationV2 `json:"presentation,omitempty"`
	// Options describes the settings words exposed by this package's layout.
	Options *coreoptions.Schema `json:"options,omitempty"`
	// Source names the repository and commit the core was built from and,
	// for a port, the upstream it follows. Required for mister-port.
	Source *SourceV2 `json:"source,omitempty"`
	// Credits are short lines naming the core's authors, shown on its
	// About screen. Optional.
	Credits []string `json:"credits,omitempty"`
}

// SourceV2 is where a core's source lives: the repository and exact commit
// it was built from (its corresponding source) and, for a port, the upstream
// repository and the upstream commit last merged into it. Display and
// provenance only; it never affects admission, media or launch. The toml
// tags let a publish spec carry it unchanged.
type SourceV2 struct {
	Repo           string `json:"repo" toml:"repo"`
	Commit         string `json:"commit" toml:"commit"`
	UpstreamRepo   string `json:"upstream_repo,omitempty" toml:"upstream_repo"`
	UpstreamCommit string `json:"upstream_commit,omitempty" toml:"upstream_commit"`
}

const (
	maxCredits     = 32
	maxCreditBytes = 128
)

func validateSourceV2(s SourceV2, origin CoreOrigin) error {
	if !validCatalogURL(s.Repo, false) {
		return errors.New("invalid repo URL")
	}
	if !hex40RE.MatchString(s.Commit) {
		return errors.New("commit must be a 40-hex commit id")
	}
	if (s.UpstreamRepo == "") != (s.UpstreamCommit == "") {
		return errors.New("upstream_repo and upstream_commit go together")
	}
	if s.UpstreamRepo != "" {
		if !validCatalogURL(s.UpstreamRepo, false) {
			return errors.New("invalid upstream_repo URL")
		}
		if !hex40RE.MatchString(s.UpstreamCommit) {
			return errors.New("upstream_commit must be a 40-hex commit id")
		}
	}
	if origin == OriginMiSTerPort && s.UpstreamRepo == "" {
		return errors.New("a mister-port names its upstream")
	}
	return nil
}

func validateCredits(credits []string) error {
	if len(credits) > maxCredits {
		return errors.New("too many credits")
	}
	for _, c := range credits {
		if err := cleanText(c, true, maxCreditBytes, false); err != nil {
			return fmt.Errorf("credit: %w", err)
		}
	}
	return nil
}

// PresentationV2 is how a launcher presents a core on Home and its machine
// screen: display text only. It never affects admission, media or launch.
// The toml tags let a publish spec carry it unchanged.
type PresentationV2 struct {
	// FamilyLabel names the core's family (family_id) on Home, for example
	// "ZX Spectrum" for every Spectrum model.
	FamilyLabel string `json:"family_label,omitempty" toml:"family_label"`
	// Order places the core among the catalog's cores (lower first); Home
	// lists families in the order of their first core.
	Order int `json:"order,omitempty" toml:"order"`
	// Mark is the short badge, Model the short model name within a family.
	Mark  string `json:"mark,omitempty" toml:"mark"`
	Model string `json:"model,omitempty" toml:"model"`
	// Media says what the machine loads; Disk and Cassette split it for a
	// machine with both. Hint is the one-line start help. Drive names the
	// disk drive. Shelf offers "Your disks".
	Media    string   `json:"media,omitempty" toml:"media"`
	Disk     string   `json:"disk,omitempty" toml:"disk"`
	Cassette string   `json:"cassette,omitempty" toml:"cassette"`
	Hint     string   `json:"hint,omitempty" toml:"hint"`
	Drive    string   `json:"drive,omitempty" toml:"drive"`
	Shelf    bool     `json:"shelf,omitempty" toml:"shelf"`
	Facts    []FactV2 `json:"facts,omitempty" toml:"facts"`
	// Maker groups families under one heading on the systems wall, for
	// example "Sinclair". Year is the machine's first release year as
	// shown, for example "1982".
	Maker string `json:"maker,omitempty" toml:"maker"`
	Year  string `json:"year,omitempty" toml:"year"`
	// Room is the id of the room a family tile opens for this core, such as
	// example.core for a machine with its own core screen. Empty opens the
	// shared system setup room.
	Room string `json:"room,omitempty" toml:"room"`
}

// FactV2 is one fixed fact the machine screen lists, such as Memory: 48K.
type FactV2 struct {
	Label string `json:"label" toml:"label"`
	Value string `json:"value" toml:"value"`
}

// ValidRoomID reports whether id matches the room.toml id rule. A
// presentation's room names a room by this id.
func ValidRoomID(id string) bool {
	return roomIDRE.MatchString(id)
}

const maxPresentationFacts = 12

var presentationYearRE = regexp.MustCompile(`^[0-9]{4}$`)

func validatePresentationV2(p PresentationV2) error {
	if p.Order < 0 || p.Order > 9999 {
		return errors.New("order out of range")
	}
	for name, v := range map[string]string{"family_label": p.FamilyLabel, "mark": p.Mark, "model": p.Model, "media": p.Media, "disk": p.Disk, "cassette": p.Cassette, "hint": p.Hint, "drive": p.Drive, "maker": p.Maker} {
		if err := cleanText(v, false, 128, false); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	if p.Year != "" && !presentationYearRE.MatchString(p.Year) {
		return errors.New("year: want four digits")
	}
	if p.Room != "" && !ValidRoomID(p.Room) {
		return errors.New("room: invalid room id")
	}
	if len(p.Facts) > maxPresentationFacts {
		return errors.New("too many facts")
	}
	for _, f := range p.Facts {
		if err := cleanText(f.Label, true, 32, false); err != nil {
			return fmt.Errorf("fact label: %w", err)
		}
		if err := cleanText(f.Value, true, 128, false); err != nil {
			return fmt.Errorf("fact value: %w", err)
		}
	}
	return nil
}

type RoomV2 struct {
	ID            string    `json:"id"`
	Title         string    `json:"title"`
	Author        string    `json:"author"`
	Version       string    `json:"version"`
	MinUIAPI      int64     `json:"min_ui_api"`
	Description   string    `json:"description"`
	PreviewImages []BlobRef `json:"preview_images,omitempty"`
	URL           string    `json:"url"`
	SHA256        string    `json:"sha256"`
	Size          int64     `json:"size"`
}

type ThemeV2 struct {
	ID            string    `json:"id"`
	Title         string    `json:"title"`
	Author        string    `json:"author"`
	Version       string    `json:"version"`
	MinUIAPI      int64     `json:"min_ui_api"`
	Description   string    `json:"description"`
	PreviewImages []BlobRef `json:"preview_images,omitempty"`
	URL           string    `json:"url"`
	SHA256        string    `json:"sha256"`
	Size          int64     `json:"size"`
}

type SoftwareV2 struct {
	ID            string   `json:"id"`
	Version       string   `json:"version"`
	Platform      string   `json:"platform"`
	PublishedAt   string   `json:"published_at"`
	ReleaseNotes  string   `json:"release_notes,omitempty"`
	AddedProfiles []string `json:"added_profiles,omitempty"`
	// BaseContract is the bundle manifest's base_contract: a kit runs the
	// bundle only when its base image provides exactly this contract.
	// Optional; without it a kit learns the contract from the bundle.
	BaseContract string `json:"base_contract,omitempty"`
	URL          string `json:"url"`
	SHA256       string `json:"sha256"`
	Size         int64  `json:"size"`
}

type OSImageV2 struct {
	ID           string `json:"id"`
	Version      string `json:"version"`
	Platform     string `json:"platform"`
	PublishedAt  string `json:"published_at"`
	ReleaseNotes string `json:"release_notes,omitempty"`
	URL          string `json:"url"`
	SHA256       string `json:"sha256"`
	Size         int64  `json:"size"`
}

// Firmware entry kinds: a core's named ROM, or a disk for a core (the
// PC/XT's FreeDOS boot disk, or a core's General MIDI SoundFont).
const (
	FirmwareKindROM       = "firmware"
	FirmwareKindDisk      = "disk"
	FirmwareKindSoundFont = "soundfont"
)

// MaxFirmwareArchive bounds a firmware entry's archive (including a SoundFont bank).
const MaxFirmwareArchive = 17 << 20

// FirmwareV2 is one firmware image or disk FES may ship for a core, as the
// same object a kit software bundle carries beside FES: the archive is a
// plain tar of manifest.json, the image and any licence text. The entry
// repeats what a launcher shows before downloading it; the kit refuses an
// archive whose manifest disagrees.
type FirmwareV2 struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	Name        string `json:"name"`
	Version     string `json:"version"`
	CoreID      string `json:"core_id"`
	ROMID       string `json:"rom_id,omitempty"`
	Licence     string `json:"licence"`
	LicenceName string `json:"licence_name"`
	URL         string `json:"url"`
	SHA256      string `json:"sha256"`
	Size        int64  `json:"size"`
}

// MaxStarterGameArchive bounds a starter game entry's archive.
const MaxStarterGameArchive = 9 << 20

// StarterGameV2 is one free game FES may install for a system. The archive
// is a plain tar of manifest.json, the game file and its licence text; the
// kit refuses one whose manifest disagrees with the entry. A game names its
// system, not a core: any core for that system plays it.
type StarterGameV2 struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Version     string `json:"version"`
	System      string `json:"system"`
	Author      string `json:"author"`
	Licence     string `json:"licence"`
	LicenceName string `json:"licence_name"`
	URL         string `json:"url"`
	SHA256      string `json:"sha256"`
	Size        int64  `json:"size"`
}

// LoadIndexV2 reads, bounds-checks, and validates a Catalog v2 JSON file.
func LoadIndexV2(path string) (IndexV2, error) {
	f, err := os.Open(path)
	if err != nil {
		return IndexV2{}, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, MaxIndexV2Size+1))
	if err != nil {
		return IndexV2{}, err
	}
	if len(data) > MaxIndexV2Size {
		return IndexV2{}, errors.New("catalog v2 exceeds size limit")
	}
	return DecodeIndexV2(data)
}

// DecodeIndexV2 strictly decodes and validates a Catalog v2 JSON document.
func DecodeIndexV2(data []byte) (IndexV2, error) {
	if len(data) == 0 || len(data) > MaxIndexV2Size || !utf8.Valid(data) {
		return IndexV2{}, errors.New("catalog v2 must be bounded valid UTF-8")
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	var idx IndexV2
	if err := d.Decode(&idx); err != nil {
		return IndexV2{}, err
	}
	var extra any
	if d.Decode(&extra) != io.EOF {
		return IndexV2{}, errors.New("invalid trailing catalog v2 data")
	}
	if err := validateIndexV2(idx); err != nil {
		return IndexV2{}, err
	}
	return idx, nil
}

// CanonicalizeIndexV2 validates UTF-8 JSON and produces canonical bytes matching
// the v2 publisher canonicalizer.
func CanonicalizeIndexV2(data []byte) ([]byte, error) {
	var body any
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(&body); err != nil {
		return nil, err
	}
	var extra any
	if decoder.Decode(&extra) != io.EOF {
		return nil, errors.New("invalid trailing catalog v2 data")
	}
	var canonical bytes.Buffer
	if err := writeCanonical(&canonical, body); err != nil {
		return nil, err
	}
	return canonical.Bytes(), nil
}

func validateIndexV2(idx IndexV2) error {
	if idx.SchemaVersion != SchemaVersionV2 {
		return fmt.Errorf("unsupported catalog schema_version %d", idx.SchemaVersion)
	}
	if !name.MatchString(idx.PublisherID) {
		return errors.New("invalid catalog publisher_id")
	}
	if idx.Channel != "stable" && idx.Channel != "experimental" && idx.Channel != "nightly" {
		return errors.New("invalid catalog channel")
	}
	if _, err := time.Parse(time.RFC3339, idx.PublishedAt); err != nil {
		return errors.New("invalid catalog published_at")
	}

	type coreBoardKey struct {
		coreID   string
		platform string
	}
	seenCores := make(map[coreBoardKey]bool, len(idx.Cores))
	for i, c := range idx.Cores {
		if err := validateCoreV2(c); err != nil {
			return fmt.Errorf("cores[%d]: %w", i, err)
		}
		k := coreBoardKey{coreID: c.CoreID, platform: c.Compatibility.Platform}
		if seenCores[k] {
			return fmt.Errorf("cores[%d]: duplicate core_id %q for platform %q", i, c.CoreID, c.Compatibility.Platform)
		}
		seenCores[k] = true
	}

	seenRooms := make(map[string]bool, len(idx.Rooms))
	for i, r := range idx.Rooms {
		if err := validatePackV2(r.ID, r.Title, r.Author, r.Version, r.MinUIAPI, r.Description, r.PreviewImages, r.URL, r.SHA256, r.Size); err != nil {
			return fmt.Errorf("rooms[%d]: %w", i, err)
		}
		if seenRooms[r.ID] {
			return fmt.Errorf("rooms[%d]: duplicate id %q", i, r.ID)
		}
		seenRooms[r.ID] = true
	}

	seenThemes := make(map[string]bool, len(idx.Themes))
	for i, th := range idx.Themes {
		if err := validatePackV2(th.ID, th.Title, th.Author, th.Version, th.MinUIAPI, th.Description, th.PreviewImages, th.URL, th.SHA256, th.Size); err != nil {
			return fmt.Errorf("themes[%d]: %w", i, err)
		}
		if seenThemes[th.ID] {
			return fmt.Errorf("themes[%d]: duplicate id %q", i, th.ID)
		}
		seenThemes[th.ID] = true
	}

	seenSW := make(map[string]bool, len(idx.KitSoftware))
	for i, sw := range idx.KitSoftware {
		if err := validateSoftwareV2(sw); err != nil {
			return fmt.Errorf("kit_software[%d]: %w", i, err)
		}
		if seenSW[sw.ID] {
			return fmt.Errorf("kit_software[%d]: duplicate id %q", i, sw.ID)
		}
		seenSW[sw.ID] = true
	}

	seenOS := make(map[string]bool, len(idx.OSImages))
	for i, img := range idx.OSImages {
		if err := validateOSImageV2(img); err != nil {
			return fmt.Errorf("os_images[%d]: %w", i, err)
		}
		if seenOS[img.ID] {
			return fmt.Errorf("os_images[%d]: duplicate id %q", i, img.ID)
		}
		seenOS[img.ID] = true
	}

	seenFW := make(map[string]bool, len(idx.Firmware))
	seenUse := make(map[[3]string]string, len(idx.Firmware))
	for i, fw := range idx.Firmware {
		if err := validateFirmwareV2(fw); err != nil {
			return fmt.Errorf("firmware[%d]: %w", i, err)
		}
		if seenFW[fw.ID] {
			return fmt.Errorf("firmware[%d]: duplicate id %q", i, fw.ID)
		}
		seenFW[fw.ID] = true
		// One image per core and ROM, and one disk per core, as a bundle.
		use := [3]string{fw.Kind, fw.CoreID, fw.ROMID}
		if first, ok := seenUse[use]; ok {
			return fmt.Errorf("firmware[%d]: %s already serves %s %s", i, first, fw.CoreID, fw.ROMID)
		}
		seenUse[use] = fw.ID
	}

	seenGame := make(map[string]bool, len(idx.StarterGames))
	for i, game := range idx.StarterGames {
		if err := validateStarterGameV2(game); err != nil {
			return fmt.Errorf("starter_games[%d]: %w", i, err)
		}
		if seenGame[game.ID] {
			return fmt.Errorf("starter_games[%d]: duplicate id %q", i, game.ID)
		}
		seenGame[game.ID] = true
	}

	return nil
}

func validateCoreV2(c CoreV2) error {
	if !coreV2RE.MatchString(c.CoreID) {
		return errors.New("invalid core_id")
	}
	if !identRE.MatchString(c.System) {
		return errors.New("invalid system")
	}
	if !name.MatchString(c.FamilyID) {
		return errors.New("invalid family_id")
	}
	if err := cleanText(c.Label, true, 128, false); err != nil {
		return fmt.Errorf("label: %w", err)
	}
	if err := cleanText(c.Description, false, 2048, false); err != nil {
		return fmt.Errorf("description: %w", err)
	}
	switch c.CoreClass {
	case ClassComputer, ClassConsole, ClassHandheld, ClassArcade, ClassUtility:
	default:
		return errors.New("invalid core_class")
	}
	if c.SystemGroup != "" && !name.MatchString(c.SystemGroup) {
		return errors.New("invalid system_group")
	}
	switch c.Origin {
	case OriginFESNative, OriginMiSTerRBF, OriginMiSTerPort, OriginCommunity:
	default:
		return errors.New("invalid origin")
	}
	if c.Origin == OriginMiSTerPort && c.Source == nil {
		return errors.New("a mister-port must carry source")
	}
	switch c.Standing {
	case StandingTier1, StandingSupported, StandingExperimental, StandingDiagnostic:
	default:
		return errors.New("invalid standing")
	}
	switch c.ReleaseScope {
	case "", ReleaseV1, ReleaseV2, ReleaseHeldBack:
	default:
		return errors.New("invalid release_scope")
	}
	if !semverRE.MatchString(c.Version) {
		return errors.New("version must be full SemVer")
	}
	if err := cleanText(c.License, true, 128, false); err != nil {
		return fmt.Errorf("license: %w", err)
	}
	if c.Homepage != "" && !validCatalogURL(c.Homepage, false) {
		return errors.New("invalid homepage URL")
	}
	if err := cleanText(c.ReleaseNotes, false, 4096, true); err != nil {
		return fmt.Errorf("release_notes: %w", err)
	}
	if c.Icon != nil {
		if err := validateBlobRef(*c.Icon, 4<<20); err != nil {
			return fmt.Errorf("icon: %w", err)
		}
	}
	if err := validateCompatibilityV2(c.Compatibility); err != nil {
		return fmt.Errorf("compatibility: %w", err)
	}
	if err := validateMediaProfileV2(c.MediaProfile); err != nil {
		return fmt.Errorf("media_profile: %w", err)
	}
	if err := validateOptionsV2(c); err != nil {
		return fmt.Errorf("options: %w", err)
	}
	if c.Presentation != nil {
		if err := validatePresentationV2(*c.Presentation); err != nil {
			return fmt.Errorf("presentation: %w", err)
		}
	}
	if c.Source != nil {
		if err := validateSourceV2(*c.Source, c.Origin); err != nil {
			return fmt.Errorf("source: %w", err)
		}
	}
	if err := validateCredits(c.Credits); err != nil {
		return fmt.Errorf("credits: %w", err)
	}
	if err := validateArtifactV2(c.Artifact); err != nil {
		return fmt.Errorf("artifact: %w", err)
	}
	return nil
}

// Only a sealed core can declare a settings layout. The runtime checks the
// selected package again and owns which words and encodings it can restore.
func validateOptionsV2(c CoreV2) error {
	if c.Options == nil {
		return nil
	}
	if c.Artifact.Kind != ArtifactFCore {
		return errors.New("options require an fcore")
	}
	if err := c.Options.Validate(); err != nil {
		return err
	}
	seen := make(map[int]bool)
	for _, o := range c.Options.Options {
		if seen[o.Word] {
			return fmt.Errorf("duplicate settings word %d", o.Word)
		}
		seen[o.Word] = true
	}
	for _, iface := range c.Compatibility.RequiredInterfaces {
		if iface.ID == c.Options.Layout && iface.Major == 1 {
			return nil
		}
	}
	return fmt.Errorf("package must require %s 1.x", c.Options.Layout)
}

func validateCompatibilityV2(c CompatibilityV2) error {
	if !identRE.MatchString(c.Platform) {
		return errors.New("invalid platform")
	}
	if !identRE.MatchString(c.ProgrammingProfile) {
		return errors.New("invalid programming_profile")
	}
	if !identRE.MatchString(c.ABI.ID) || c.ABI.Major < 1 || c.ABI.Major > 65535 || c.ABI.Minor < 0 || c.ABI.Minor > 65535 {
		return errors.New("invalid abi")
	}
	seen := make(map[string]bool, len(c.RequiredInterfaces))
	for _, iface := range c.RequiredInterfaces {
		if !identRE.MatchString(iface.ID) || iface.Major < 1 || iface.Major > 65535 || iface.Minor < 0 || iface.Minor > 65535 || seen[iface.ID] {
			return errors.New("invalid or duplicate required_interface")
		}
		seen[iface.ID] = true
	}
	return nil
}

func validateMediaProfileV2(m MediaProfileV2) error {
	for _, ext := range m.Extensions {
		if !strings.HasPrefix(ext, ".") || len(ext) < 2 || len(ext) > 16 || strings.ContainsAny(ext, " \t\r\n/\\\x00") {
			return errors.New("invalid extension")
		}
	}
	if err := cleanText(m.SystemMenuLabel, false, 128, false); err != nil {
		return fmt.Errorf("system_menu_label: %w", err)
	}
	for _, fw := range m.FirmwareRequired {
		if err := cleanText(fw, true, 128, false); err != nil {
			return fmt.Errorf("firmware_required: %w", err)
		}
	}
	if err := cleanText(m.FirmwareFile, false, 160, false); err != nil {
		return fmt.Errorf("firmware_file: %w", err)
	}
	for _, dir := range m.SuggestedFolders {
		if !validPath(dir) {
			return errors.New("invalid suggested_folder")
		}
	}
	return nil
}

func validateArtifactV2(a ArtifactV2) error {
	switch a.Kind {
	case ArtifactFCore:
		if a.UpstreamURL != "" || len(a.MirrorURLs) != 0 || a.RBFSHA256 != "" || a.RBFSize != 0 ||
			a.TargetDevice != "" || a.BuildRepository != "" || a.BuildRevision != "" || a.Toolchain != "" {
			return errors.New("fcore artifact cannot carry mister-rbf-recipe fields")
		}
		if !validCatalogURL(a.URL, true) {
			return errors.New("invalid fcore url")
		}
		if !digest.MatchString(a.SHA256) || !digest.MatchString(a.PackageID) {
			return errors.New("invalid fcore digest or package_id")
		}
		if a.Size < 1 || a.Size > corepackage.MaxArchiveSize {
			return errors.New("invalid fcore size")
		}
		if err := validateVideoReferences(a.VideoParts); err != nil {
			return err
		}
		return nil

	case ArtifactMiSTerRBFRecipe:
		if a.URL != "" || a.SHA256 != "" || a.Size != 0 || a.PackageID != "" || len(a.VideoParts) != 0 {
			return errors.New("mister-rbf-recipe artifact cannot carry fcore fields")
		}
		if !validCatalogURL(a.UpstreamURL, true) {
			return errors.New("invalid upstream_url")
		}
		for _, m := range a.MirrorURLs {
			if !validCatalogURL(m, true) {
				return errors.New("invalid mirror_url")
			}
		}
		if !digest.MatchString(a.RBFSHA256) {
			return errors.New("invalid rbf_sha256")
		}
		if a.RBFSize < 1 || a.RBFSize > corepackage.MaxPayloadSize {
			return errors.New("invalid rbf_size")
		}
		if err := cleanText(a.TargetDevice, true, 64, false); err != nil {
			return fmt.Errorf("target_device: %w", err)
		}
		if a.BuildRepository != "" && !validCatalogURL(a.BuildRepository, false) {
			return errors.New("invalid build_repository")
		}
		if a.BuildRevision != "" && !hex40RE.MatchString(a.BuildRevision) {
			return errors.New("invalid build_revision")
		}
		if err := cleanText(a.Toolchain, false, 1024, false); err != nil {
			return fmt.Errorf("toolchain: %w", err)
		}
		return nil

	default:
		return errors.New("invalid artifact kind")
	}
}

func validatePackV2(id, title, author, version string, minUIAPI int64, desc string, previews []BlobRef, rawURL, sha string, size int64) error {
	if !name.MatchString(id) {
		return errors.New("invalid id")
	}
	if err := cleanText(title, true, 128, false); err != nil {
		return fmt.Errorf("title: %w", err)
	}
	if err := cleanText(author, true, 128, false); err != nil {
		return fmt.Errorf("author: %w", err)
	}
	if err := cleanText(version, true, 64, false); err != nil {
		return fmt.Errorf("version: %w", err)
	}
	if minUIAPI < 1 {
		return errors.New("min_ui_api must be >= 1")
	}
	if err := cleanText(desc, false, 2048, true); err != nil {
		return fmt.Errorf("description: %w", err)
	}
	for _, p := range previews {
		if err := validateBlobRef(p, 8<<20); err != nil {
			return fmt.Errorf("preview_images: %w", err)
		}
	}
	if !validCatalogURL(rawURL, true) {
		return errors.New("invalid url")
	}
	if !digest.MatchString(sha) || size < 1 || size > 128<<20 {
		return errors.New("invalid sha256 or size")
	}
	return nil
}

func validateSoftwareV2(sw SoftwareV2) error {
	if !name.MatchString(sw.ID) {
		return errors.New("invalid id")
	}
	if err := cleanText(sw.Version, true, 64, false); err != nil {
		return fmt.Errorf("version: %w", err)
	}
	if !identRE.MatchString(sw.Platform) {
		return errors.New("invalid platform")
	}
	if _, err := time.Parse(time.RFC3339, sw.PublishedAt); err != nil {
		return errors.New("invalid published_at")
	}
	if err := cleanText(sw.ReleaseNotes, false, 4096, true); err != nil {
		return fmt.Errorf("release_notes: %w", err)
	}
	for _, prof := range sw.AddedProfiles {
		if !identRE.MatchString(prof) {
			return errors.New("invalid added_profile")
		}
	}
	if sw.BaseContract != "" && !softwareContractRE.MatchString(sw.BaseContract) {
		return errors.New("invalid base_contract")
	}
	if !validCatalogURL(sw.URL, true) || !digest.MatchString(sw.SHA256) || sw.Size < 1 || sw.Size > 512<<20 {
		return errors.New("invalid bundle artifact")
	}
	return nil
}

func validateOSImageV2(img OSImageV2) error {
	if !name.MatchString(img.ID) {
		return errors.New("invalid id")
	}
	if err := cleanText(img.Version, true, 64, false); err != nil {
		return fmt.Errorf("version: %w", err)
	}
	if !identRE.MatchString(img.Platform) {
		return errors.New("invalid platform")
	}
	if _, err := time.Parse(time.RFC3339, img.PublishedAt); err != nil {
		return errors.New("invalid published_at")
	}
	if err := cleanText(img.ReleaseNotes, false, 4096, true); err != nil {
		return fmt.Errorf("release_notes: %w", err)
	}
	if !validCatalogURL(img.URL, true) || !digest.MatchString(img.SHA256) || img.Size < 1 || img.Size > 4<<30 {
		return errors.New("invalid image artifact")
	}
	return nil
}

var firmwareIDRE = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{0,63}$`)

func validateFirmwareV2(fw FirmwareV2) error {
	if !firmwareIDRE.MatchString(fw.ID) {
		return errors.New("invalid id")
	}
	switch fw.Kind {
	case FirmwareKindROM:
		if !identRE.MatchString(fw.ROMID) {
			return errors.New("invalid rom_id")
		}
	case FirmwareKindDisk:
		if fw.ROMID != "" {
			return errors.New("a disk names no rom_id")
		}
	case FirmwareKindSoundFont:
		if fw.ROMID != "" {
			return errors.New("a soundfont names no rom_id")
		}
	default:
		return errors.New("invalid kind")
	}
	if !coreV2RE.MatchString(fw.CoreID) {
		return errors.New("invalid core_id")
	}
	for _, f := range []struct{ name, value string }{{"name", fw.Name}, {"version", fw.Version}, {"licence", fw.Licence}, {"licence_name", fw.LicenceName}} {
		if err := cleanText(f.value, true, 128, false); err != nil {
			return fmt.Errorf("%s: %w", f.name, err)
		}
	}
	if !validCatalogURL(fw.URL, true) || !digest.MatchString(fw.SHA256) || fw.Size < 1 || fw.Size > MaxFirmwareArchive {
		return errors.New("invalid archive")
	}
	return nil
}

func validateStarterGameV2(game StarterGameV2) error {
	if !firmwareIDRE.MatchString(game.ID) {
		return errors.New("invalid id")
	}
	if !identRE.MatchString(game.System) {
		return errors.New("invalid system")
	}
	for _, f := range []struct{ name, value string }{{"name", game.Name}, {"version", game.Version}, {"author", game.Author}, {"licence", game.Licence}, {"licence_name", game.LicenceName}} {
		if err := cleanText(f.value, true, 128, false); err != nil {
			return fmt.Errorf("%s: %w", f.name, err)
		}
	}
	if !validCatalogURL(game.URL, true) || !digest.MatchString(game.SHA256) || game.Size < 1 || game.Size > MaxStarterGameArchive {
		return errors.New("invalid archive")
	}
	return nil
}

func validateBlobRef(b BlobRef, maxBytes int64) error {
	if !validCatalogURL(b.URL, true) {
		return errors.New("invalid url")
	}
	if !digest.MatchString(b.SHA256) {
		return errors.New("invalid sha256")
	}
	if b.Size < 1 || b.Size > maxBytes {
		return errors.New("invalid size")
	}
	return nil
}

func validCatalogURL(raw string, allowRelative bool) bool {
	if raw == "" || strings.ContainsAny(raw, "\x00\r\n\t ") {
		return false
	}
	if allowRelative && validPath(raw) {
		return true
	}
	if !strings.HasPrefix(raw, "https://") {
		return false
	}
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Host != "" && u.User == nil
}

func cleanText(s string, nonempty bool, maxBytes int, allowMultiline bool) error {
	if nonempty && strings.TrimSpace(s) == "" {
		return errors.New("must not be empty")
	}
	if maxBytes > 0 && len(s) > maxBytes {
		return fmt.Errorf("exceeds %d bytes", maxBytes)
	}
	for _, r := range s {
		if allowMultiline && (r == '\n' || r == '\t') {
			continue
		}
		if r < 0x20 || (r >= 0x7f && r <= 0x9f) {
			return errors.New("contains control character")
		}
	}
	return nil
}
