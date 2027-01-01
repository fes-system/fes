// Package fogcast contains the host-side FogCast configuration and services.
package fogcast

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/librarymedia"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/pelletier/go-toml/v2"
)

type Paths struct {
	CorePackages string

	Config          string
	Index           string
	Staging         string
	MetadataRoot    string
	UserLibrary     string
	LibrarySettings string
	MediaIndex      string
	MediaCache      string
}

func DefaultPaths() (Paths, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Paths{}, fmt.Errorf("find home directory: %w", err)
	}
	share := filepath.Join(home, ".local", "share", "fogcast")
	cache := filepath.Join(home, ".cache", "fogcast")
	return Paths{
		CorePackages:    filepath.Join(share, "core-packages"),
		Config:          filepath.Join(home, ".config", "fogcast", "config.toml"),
		Index:           filepath.Join(share, "library.sqlite3"),
		Staging:         filepath.Join(cache, "staging"),
		MetadataRoot:    filepath.Join(cache, "metadata"),
		UserLibrary:     filepath.Join(share, "library-user.sqlite3"),
		LibrarySettings: filepath.Join(share, "library-settings.json"),
		MediaIndex:      filepath.Join(share, "library-media.sqlite3"),
		MediaCache:      filepath.Join(cache, "library-media"),
	}, nil
}

const (
	// DefaultAgentBaseURL is the fogcast agent origin when base_url is
	// omitted. The operator runs the host where that tunnel already exists.
	DefaultAgentBaseURL = "http://127.0.0.1:18182"
)

type Config struct {
	// StorageConfigPath is selected by the API composition beside its canonical config.
	StorageConfigPath   string
	CoreCatalogPath     string
	CoreLibrarySourceID string
	BaseURL             string
	Token               string
	Targets             []TargetConfig
	SelectedTarget      string
	MetadataRoot        string
	RequestTimeout      time.Duration
	UploadTimeout       time.Duration
	Libraries           []catalog.Root
	RemoteInput         RemoteInputConfig
	ZX81MachineROM      ZX81MachineROMConfig
	Media               MediaConfig
	Firmware            FirmwareConfig
	Midi                MidiConfig
	Net                 protocol.NetSettings
	Serial              protocol.SerialSettings
	CorePackages        CorePackagesConfig
	FolderWatch         FolderWatchConfig
	Metadata            MetadataConfig
	LibraryMedia        []librarymedia.Root
	Library             LibraryConfig
	LibrarySources      []LibrarySourceConfig
	LibrarySourceToken  string
	// MeshEnsure is the production ensure seam. It defaults off. Open
	// records it and does not dial; EnableMeshContent turns the seam on
	// only when this is true. The default stays off until a source that
	// does not advertise can fall back to the legacy launch, and until
	// the kit's home host is the content source.
	MeshEnsure bool
	// MeshPlacement is production placement. It defaults off. Open
	// records it and EnableMeshPlacement turns it on.
	MeshPlacement MeshPlacementConfig
}

// MeshPlacementConfig is the [mesh] placement switch and the household
// node ids placement reads. An empty id is unset. DisplayPreference is
// the household display preference. Override is the advanced override:
// it selects that node only when that node can already run the title.
type MeshPlacementConfig struct {
	Enabled           bool
	DisplayPreference string
	Override          string
}

// TargetConfig describes one named MiSTer agent. Disabled targets may omit
// Address and Agent so an operator can add them before they are online.
// AgentSet and PreviousName are in-memory write markers and are never persisted.
type TargetConfig struct {
	TargetID     string
	Name         string
	Enabled      bool
	Address      string
	Agent        string
	AgentSet     bool
	PreviousName string
}

// NodeID is this kit's stable mesh node id. It is TargetID. Phase 1 does
// not mint a second identifier, including when a kit later gains a shell.
func (t TargetConfig) NodeID() string { return t.TargetID }

type LibraryConfig struct {
	AttractIdleSeconds int
	PreferredRegions   []string
	VideoProfile       string
	Libraries          []catalog.Root
	LibrariesRevision  string
	Targets            []TargetConfig
	SelectedTarget     string
	// WatchRoot is the SMB share root containing table-mapped library folders.
	// The scanner uses only operator-configured local [[libraries]] mounts.
	WatchRoot string
}

// LibraryAddition atomically adds one library root inside PatchLibrarySettings.
type LibraryAddition struct {
	System              protocol.System
	Path                string
	OnlyIfSystemMissing bool
}

type LibraryConfigPatch struct {
	PrepareTarget             *string
	AttractIdleSeconds        *int
	PreferredRegions          *[]string
	VideoProfile              *string
	Libraries                 *[]catalog.Root
	AddLibrary                *LibraryAddition
	ExpectedLibrariesRevision *string
	Targets                   *[]TargetConfig
	SelectedTarget            *string
	// ScanInBackground answers once the settings are saved and scans the
	// changed roots afterwards, as StartLibraryRootScan does: a network share
	// can take minutes, and the launcher follows the scan's progress.
	ScanInBackground bool
}

// MetadataConfig contains opt-in provider-scoped presentation enrichment.
// ClientSecret is retained only in memory after loading the private config.
type MetadataConfig struct {
	Configured   bool
	Enabled      bool
	Provider     string
	ClientID     string
	ClientSecret string
	Archive      string
}

// ZX81MachineROMConfig names the host linker that fills the empty ZX81 machine
// ROM after the sealed package identity is fixed. An empty config leaves launch
// unchanged.
type ZX81MachineROMConfig struct {
	Python    string
	Script    string
	Image     string
	MistralCV string
}

// RemoteInputConfig contains private remote-input composition settings. The
// target bridge is owned by mister-agent; its listen and device paths are
// target configuration, not host configuration.
type RemoteInputConfig struct {
	Enabled bool
	// LoadOnly is the kit's own host: no remote input, but it still types the
	// command that loads a game's tape or disk. It is not a file setting.
	LoadOnly bool
}

// FirmwareConfig is [firmware]. BundledDir holds the firmware objects that
// ship beside FES (see bundledfirmware); empty means none.
// CatalogDir holds the objects this host installed from the catalog (ADR
// 0014), on storage that outlives a restart; empty means the host takes
// none. A catalog object wins over a bundled one for the same core and ROM.
type FirmwareConfig struct {
	BundledDir      string
	CatalogDir      string
	PceCDSystemCard string
	MegaCDBIOS      string
	// NeoGeoBIOS is the user's own Neo Geo BIOS folder (sp-s2.sp1 or
	// neo-epo.sp1, 000-lo.lo, sfix.sfx); empty offers no Neo Geo launch.
	NeoGeoBIOS string
	// N64Boot is the folder of the user's own N64 boot ROMs (boot.rom for
	// NTSC, boot1.rom for PAL); empty offers no N64 launch.
	N64Boot        string
	PsxBIOS        string
	DreamcastBIOS  string
	NDSSystemDir   string
	DreamcastFlash string
	// Mister is the user's own boot ROM files for MiSTer ports
	// ([firmware.mister], keyed as misterBootROMs declares), each a clean
	// absolute path. A port without one keeps its core's built-in firmware.
	Mister map[string]string
}

// FolderWatchConfig is [library] folder_watch_seconds. Off stops the watch:
// the catalog is then scanned only when a caller asks. Interval 0 with Off
// false is the default interval.
type FolderWatchConfig struct {
	Interval time.Duration
	Off      bool
}

// CorePackagesConfig is [core_packages]. Kit makes this host a kit host: it
// reads the kit's own packages, the durable store on FESDATA3 and then the
// image's factory packages, and imports into the durable store. It ignores
// the state directory's core-packages store.
type CorePackagesConfig struct {
	Kit bool
}

// MediaConfig describes an opt-in local video preview capture.
type MediaConfig struct {
	Enabled        bool
	Decoder        string
	CaptureDevice  string
	Width          int
	Height         int
	FPSNumerator   int
	FPSDenominator int
	Bitrate        int
	GOP            int
}

type fileCoreCatalog struct {
	Path            string `toml:"path"`
	LibrarySourceID string `toml:"library_source_id"`
}

type fileConfig struct {
	CoreCatalog           fileCoreCatalog `toml:"core_catalog"`
	TargetID              string          `toml:"target_id,omitempty"`
	BaseURL               string          `toml:"base_url"`
	Token                 string          `toml:"token"`
	SelectedTarget        string          `toml:"selected_target"`
	Targets               []fileTarget    `toml:"targets"`
	RequestTimeoutSeconds int64           `toml:"request_timeout_seconds"`
	UploadTimeoutSeconds  int64           `toml:"upload_timeout_seconds"`
	// State and Staging are the catalog directories. They stay out of the
	// decoded Config; PathsForConfig is the reader. Both must be set
	// together, and both must be absolute, so a read-only config does not
	// grow state beside itself.
	State              string                `toml:"state,omitempty"`
	Staging            string                `toml:"staging,omitempty"`
	Libraries          []fileLibrary         `toml:"libraries"`
	LibrarySources     []LibrarySourceConfig `toml:"library_sources,omitempty"`
	LibrarySourceToken string                `toml:"library_source_token,omitempty"`
	RemoteInput        fileRemoteInput       `toml:"remote_input"`
	ZX81MachineROM     fileZX81MachineROM    `toml:"zx81_machine_rom"`
	Media              fileMedia             `toml:"media"`
	Firmware           *fileFirmware         `toml:"firmware"`
	Midi               *fileMidi             `toml:"midi"`
	Net                *fileNet              `toml:"net"`
	Serial             *fileSerial           `toml:"serial"`
	CorePackages       *fileCorePackages     `toml:"core_packages"`
	Metadata           *fileMetadata         `toml:"metadata"`
	LibraryMedia       []fileLibraryMedia    `toml:"library_media"`
	Library            *fileLibrarySettings  `toml:"library"`
	Mesh               *fileMesh             `toml:"mesh"`
}

type fileFirmware struct {
	BundledDir      string            `toml:"bundled_dir"`
	CatalogDir      string            `toml:"catalog_dir"`
	PceCDSystemCard string            `toml:"pce_cd_system_card"`
	MegaCDBIOS      string            `toml:"mega_cd_bios"`
	NeoGeoBIOS      string            `toml:"neogeo_bios"`
	N64Boot         string            `toml:"n64_boot"`
	PsxBIOS         string            `toml:"psx_bios"`
	NDSSystemDir    string            `toml:"nds_system_dir"`
	DreamcastBIOS   string            `toml:"dreamcast_bios"`
	DreamcastFlash  string            `toml:"dreamcast_flash"`
	Mister          map[string]string `toml:"mister"`
}

// MidiConfig is the optional [midi] section for pc386 MPU-401 General MIDI.
// SoundFont is an optional clean absolute host path to a .sf2 file; empty lets
// the kit auto-discover /media/fat/fogcast/soundfonts/. Enabled defaults true.
type MidiConfig struct {
	SoundFont string
	Enabled   bool
}

type fileMidi struct {
	SoundFont string `toml:"soundfont"`
	Enabled   *bool  `toml:"enabled"`
}

type fileNet struct {
	Mode       string `toml:"mode"`
	Remote     string `toml:"remote"`
	ListenPort uint16 `toml:"listen_port"`
	Mac        string `toml:"mac"`
}

type fileSerial struct {
	Mode       string `toml:"mode"`
	Remote     string `toml:"remote"`
	ListenPort uint16 `toml:"listen_port"`
	TurboBaud  bool   `toml:"turbo_baud"`
}

type fileCorePackages struct {
	Kit bool `toml:"kit"`
}

type fileMesh struct {
	Ensure            *bool  `toml:"ensure"`
	Placement         *bool  `toml:"placement"`
	DisplayPreference string `toml:"display_preference,omitempty"`
	PlacementOverride string `toml:"placement_override,omitempty"`
}

type fileTarget struct {
	TargetID string `toml:"target_id,omitempty"`
	Name     string `toml:"name"`
	Enabled  bool   `toml:"enabled"`
	Address  string `toml:"address"`
	Agent    string `toml:"agent"`
}

type fileLibraryMedia struct {
	ID   string `toml:"id"`
	Root string `toml:"root"`
}

type fileLibrarySettings struct {
	AttractIdleSeconds int64    `toml:"attract_idle_seconds"`
	PreferredRegions   []string `toml:"preferred_regions"`
	VideoProfile       string   `toml:"video_profile"`
	WatchRoot          string   `toml:"watch_root"`
	// FolderWatchSeconds is the folder-watch poll interval. Omitted keeps
	// catalog.DefaultFolderWatchInterval; 0 turns the watch off.
	FolderWatchSeconds *int64 `toml:"folder_watch_seconds,omitempty"`
}

type fileMetadata struct {
	Enabled      bool   `toml:"enabled"`
	Provider     string `toml:"provider"`
	ClientID     string `toml:"client_id"`
	ClientSecret string `toml:"client_secret"`
	Archive      string `toml:"archive"`
}

type fileLibrary struct {
	ID     string          `toml:"id"`
	System protocol.System `toml:"system"`
	Root   string          `toml:"root"`
}

type fileRemoteInput struct {
	Enabled bool `toml:"enabled"`
}

type fileZX81MachineROM struct {
	Python    string `toml:"python,omitempty"`
	Script    string `toml:"script,omitempty"`
	Image     string `toml:"image,omitempty"`
	MistralCV string `toml:"mistral_cv,omitempty"`
}

type fileMedia struct {
	Enabled        bool   `toml:"enabled"`
	Decoder        string `toml:"decoder"`
	CaptureDevice  string `toml:"capture_device"`
	Width          int    `toml:"width"`
	Height         int    `toml:"height"`
	FPSNumerator   int    `toml:"fps_numerator"`
	FPSDenominator int    `toml:"fps_denominator"`
	Bitrate        int    `toml:"bitrate"`
	GOP            int    `toml:"gop"`
}

func LoadConfig(path string) (Config, error) {
	file, err := openConfigSource(path)
	if err != nil {
		return Config{}, err
	}
	defer file.Close()

	var raw fileConfig
	decoder := toml.NewDecoder(file)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&raw); err != nil {
		return Config{}, fmt.Errorf("decode FogCast config: %w", err)
	}

	targets, selectedTarget, err := normalizeLoadedTargets(raw)
	if err != nil {
		return Config{}, err
	}
	selected := targetByName(targets, selectedTarget)
	requestTimeout, err := positiveDuration("request_timeout_seconds", raw.RequestTimeoutSeconds)
	if err != nil {
		return Config{}, err
	}
	uploadTimeout, err := positiveDuration("upload_timeout_seconds", raw.UploadTimeoutSeconds)
	if err != nil {
		return Config{}, err
	}
	libraries, err := normalizeLibraries(raw.Libraries)
	if err != nil {
		return Config{}, err
	}
	sources, err := normalizeLibrarySources(raw.LibrarySources)
	if err != nil {
		return Config{}, err
	}
	if raw.LibrarySourceToken != "" && !ValidLibrarySourceToken(raw.LibrarySourceToken) {
		return Config{}, fmt.Errorf("library_source_token must contain 32 to 256 non-whitespace characters")
	}
	machineROM, err := normalizeZX81MachineROM(raw.ZX81MachineROM)
	if err != nil {
		return Config{}, err
	}
	media, err := normalizeMedia(raw.Media)
	if err != nil {
		return Config{}, err
	}
	firmware, err := normalizeFirmware(raw.Firmware)
	if err != nil {
		return Config{}, err
	}
	midi, err := normalizeMidi(raw.Midi)
	if err != nil {
		return Config{}, err
	}
	netCfg, err := normalizeNet(raw.Net)
	serial, err := normalizeSerial(raw.Serial)
	if err != nil {
		return Config{}, err
	}
	if (raw.RemoteInput.Enabled || media.Enabled) && !selected.Enabled {
		return Config{}, fmt.Errorf("selected target %q must be enabled when remote input or media is enabled", selectedTarget)
	}
	sourceInfo, err := file.Stat()
	if err != nil {
		return Config{}, fmt.Errorf("inspect FogCast config: %w", err)
	}
	metadata, err := normalizeMetadata(raw.Metadata, sourceInfo)
	if err != nil {
		return Config{}, err
	}
	libraryMedia, err := normalizeLibraryMedia(raw.LibraryMedia)
	if err != nil {
		return Config{}, err
	}
	folderWatch, err := folderWatchFrom(raw.Library)
	if err != nil {
		return Config{}, err
	}
	library, err := normalizeLibrarySettings(raw.Library)
	if err != nil {
		return Config{}, err
	}
	watchRoot, legacyRoot, err := resolveFolderWatchRoot(raw.Library, libraries)
	if err != nil {
		return Config{}, fmt.Errorf("library watch_root: %w", err)
	}
	if legacyRoot != nil {
		libraries = append(libraries, *legacyRoot)
	}
	library.WatchRoot = watchRoot
	library.Libraries = append([]catalog.Root(nil), libraries...)
	library.Targets = append([]TargetConfig(nil), targets...)
	library.SelectedTarget = selectedTarget
	placement, err := meshPlacementFrom(raw.Mesh)
	if err != nil {
		return Config{}, err
	}

	if raw.CoreCatalog.Path != "" && !validLibrarySourceID(raw.CoreCatalog.LibrarySourceID) {
		return Config{}, fmt.Errorf("core_catalog requires a stable library_source_id unique to this serving library")
	}
	return Config{
		BaseURL:            selected.Address,
		Token:              selected.Agent,
		Targets:            targets,
		SelectedTarget:     selectedTarget,
		RequestTimeout:     requestTimeout,
		UploadTimeout:      uploadTimeout,
		Libraries:          libraries,
		LibrarySources:     sources,
		LibrarySourceToken: raw.LibrarySourceToken,
		RemoteInput: RemoteInputConfig{
			Enabled: raw.RemoteInput.Enabled,
		},
		ZX81MachineROM:      machineROM,
		Media:               media,
		Firmware:            firmware,
		Midi:                midi,
		Net:                 netCfg,
		Serial:              serial,
		CorePackages:        corePackagesFrom(raw.CorePackages),
		FolderWatch:         folderWatch,
		Metadata:            metadata,
		LibraryMedia:        libraryMedia,
		Library:             library,
		MeshEnsure:          meshEnsureFrom(raw.Mesh),
		MeshPlacement:       placement,
		CoreCatalogPath:     raw.CoreCatalog.Path,
		CoreLibrarySourceID: raw.CoreCatalog.LibrarySourceID,
	}, nil
}

// LoadMetadataConfig reads only the metadata section from a FogCast config.
// Other recognized sections are decoded but not applied or validated.
func LoadMetadataConfig(path string) (MetadataConfig, error) {
	file, err := openConfigSource(path)
	if err != nil {
		return MetadataConfig{}, err
	}
	defer file.Close()

	var raw fileConfig
	decoder := toml.NewDecoder(file)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&raw); err != nil {
		return MetadataConfig{}, fmt.Errorf("decode FogCast config: %w", err)
	}
	if raw.Metadata == nil {
		return MetadataConfig{}, fmt.Errorf("decode FogCast config: metadata section is required")
	}
	sourceInfo, err := file.Stat()
	if err != nil {
		return MetadataConfig{}, fmt.Errorf("inspect FogCast config: %w", err)
	}
	return normalizeMetadata(raw.Metadata, sourceInfo)
}
