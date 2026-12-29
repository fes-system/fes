package fogcast

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/internal/discovery"
	"github.com/fes-system/fes/sources/software/librarymedia"
	"github.com/fes-system/fes/sources/software/protocol"
)

// meshPlacementFrom defaults placement off. A missing or bare [mesh]
// table stays off, and so does placement = false. The two node ids are
// optional; a value that is not a node id is rejected rather than
// ignored. The ids are read whether or not placement is on.
func meshPlacementFrom(raw *fileMesh) (MeshPlacementConfig, error) {
	if raw == nil {
		return MeshPlacementConfig{}, nil
	}
	placement := MeshPlacementConfig{
		Enabled:           raw.Placement != nil && *raw.Placement,
		DisplayPreference: strings.TrimSpace(raw.DisplayPreference),
		Override:          strings.TrimSpace(raw.PlacementOverride),
	}
	if placement.DisplayPreference != "" && !discovery.ValidID(placement.DisplayPreference) {
		return MeshPlacementConfig{}, fmt.Errorf("mesh display_preference must be a node id")
	}
	if placement.Override != "" && !discovery.ValidID(placement.Override) {
		return MeshPlacementConfig{}, fmt.Errorf("mesh placement_override must be a node id")
	}
	return placement, nil
}

// meshEnsureFrom defaults the ensure seam off. A missing or bare [mesh]
// table stays off, and so does ensure = false. ensure = true turns the
// seam on. The default stays off until #177 (legacy fallback when the
// source does not advertise) and #172 (kit home host) land.
func meshEnsureFrom(raw *fileMesh) bool {
	if raw == nil || raw.Ensure == nil {
		return false
	}
	return *raw.Ensure
}

func normalizeLoadedTargets(raw fileConfig) ([]TargetConfig, string, error) {
	if len(raw.Targets) == 0 {
		address, err := normalizeHTTPOrigin(defaultedAgentBaseURL(raw.BaseURL))
		if err != nil {
			return nil, "", err
		}
		if strings.TrimSpace(raw.Token) == "" {
			return nil, "", fmt.Errorf("token must not be empty")
		}
		return normalizeTargets([]TargetConfig{{Name: "dev", Enabled: true, Address: address, Agent: raw.Token, TargetID: raw.TargetID}}, "dev")
	}
	targets := make([]TargetConfig, 0, len(raw.Targets))
	for _, target := range raw.Targets {
		targets = append(targets, TargetConfig{
			Name: target.Name, Enabled: target.Enabled, Address: target.Address, Agent: target.Agent, TargetID: target.TargetID,
		})
	}
	return normalizeTargets(targets, raw.SelectedTarget)
}

func normalizeTargets(raw []TargetConfig, selected string) ([]TargetConfig, string, error) {
	targets := make([]TargetConfig, 0, len(raw))
	seen := make(map[string]struct{}, len(raw))
	for _, target := range raw {
		name := strings.TrimSpace(target.Name)
		if err := protocol.ValidateGameID(name); err != nil {
			return nil, "", fmt.Errorf("target name: %w", err)
		}
		if _, duplicate := seen[name]; duplicate {
			return nil, "", fmt.Errorf("duplicate target name %q", name)
		}
		address := strings.TrimSpace(target.Address)
		agent := target.Agent
		hasAddress := address != ""
		hasAgent := strings.TrimSpace(agent) != ""
		if hasAddress != hasAgent {
			return nil, "", fmt.Errorf("target %q address and agent must both be set or both be empty", name)
		}
		if target.Enabled && !hasAddress {
			return nil, "", fmt.Errorf("enabled target %q requires address and agent", name)
		}
		if hasAddress {
			var err error
			address, err = normalizeHTTPOrigin(address)
			if err != nil {
				return nil, "", fmt.Errorf("target %q address: %w", name, err)
			}
		}
		if target.TargetID != "" && !discovery.ValidID(target.TargetID) {
			return nil, "", fmt.Errorf("target %q has invalid target_id", name)
		}
		seen[name] = struct{}{}
		targets = append(targets, TargetConfig{Name: name, Enabled: target.Enabled, Address: address, Agent: agent, TargetID: target.TargetID})
	}
	selected = strings.TrimSpace(selected)
	if len(targets) == 0 {
		if selected != "" {
			return nil, "", fmt.Errorf("selected target %q does not exist", selected)
		}
		return targets, "", nil
	}
	if _, ok := seen[selected]; !ok {
		return nil, "", fmt.Errorf("selected target %q does not exist", selected)
	}
	return targets, selected, nil
}

func targetByName(targets []TargetConfig, name string) TargetConfig {
	for _, target := range targets {
		if target.Name == name {
			return target
		}
	}
	return TargetConfig{}
}

func defaultedAgentBaseURL(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return DefaultAgentBaseURL
	}
	return raw
}

func normalizeMetadata(raw *fileMetadata, sourceInfo os.FileInfo) (MetadataConfig, error) {
	if raw == nil {
		return MetadataConfig{}, nil
	}
	provider := strings.ToLower(strings.TrimSpace(raw.Provider))
	if provider != "" && provider != "igdb" && provider != "launchbox" {
		return MetadataConfig{}, fmt.Errorf("metadata provider must be igdb or launchbox")
	}
	if raw.Enabled && provider != "igdb" && provider != "launchbox" {
		return MetadataConfig{}, fmt.Errorf("metadata provider must be explicitly set when enabled")
	}
	if provider == "" {
		provider = "igdb"
	}
	if !raw.Enabled {
		return MetadataConfig{Configured: true, Provider: provider}, nil
	}
	if err := validatePrivateConfigFile(sourceInfo); err != nil {
		return MetadataConfig{}, fmt.Errorf("metadata config file: %w", err)
	}
	if provider == "launchbox" {
		archive := strings.TrimSpace(raw.Archive)
		if archive == "" || strings.TrimSpace(raw.ClientID) != "" || strings.TrimSpace(raw.ClientSecret) != "" {
			return MetadataConfig{}, fmt.Errorf("launchbox metadata requires an archive path and no credentials")
		}
		return MetadataConfig{Configured: true, Enabled: true, Provider: provider, Archive: archive}, nil
	}
	if strings.TrimSpace(raw.ClientID) == "" || strings.TrimSpace(raw.ClientSecret) == "" {
		return MetadataConfig{}, fmt.Errorf("metadata credentials are required when enabled")
	}
	return MetadataConfig{Configured: true, Enabled: true, Provider: provider, ClientID: raw.ClientID, ClientSecret: raw.ClientSecret}, nil
}

func validatePrivateConfigFile(info os.FileInfo) error {
	if info == nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 {
		return fmt.Errorf("must be a regular file with mode 0600")
	}
	return nil
}

func normalizeMedia(raw fileMedia) (MediaConfig, error) {
	if !raw.Enabled {
		return MediaConfig{}, nil
	}
	decoder := strings.ToLower(strings.TrimSpace(raw.Decoder))
	if decoder == "" {
		decoder = "mjpeg"
	}
	if decoder != "mjpeg" {
		return MediaConfig{}, fmt.Errorf("media decoder must be mjpeg")
	}
	if strings.TrimSpace(raw.CaptureDevice) == "" {
		return MediaConfig{}, fmt.Errorf("media capture device is required")
	}
	if raw.Width < 0 || raw.Height < 0 || raw.FPSNumerator < 0 || raw.FPSDenominator < 0 || raw.Bitrate < 0 || raw.GOP < 0 {
		return MediaConfig{}, fmt.Errorf("media dimensions, frame rate, bitrate, and gop must not be negative")
	}
	if (raw.FPSNumerator == 0) != (raw.FPSDenominator == 0) {
		return MediaConfig{}, fmt.Errorf("media frame rate numerator and denominator must both be set or unset")
	}
	return MediaConfig{Enabled: true, Decoder: decoder, CaptureDevice: raw.CaptureDevice, Width: raw.Width, Height: raw.Height, FPSNumerator: raw.FPSNumerator, FPSDenominator: raw.FPSDenominator, Bitrate: raw.Bitrate, GOP: raw.GOP}, nil
}

func normalizeZX81MachineROM(raw fileZX81MachineROM) (ZX81MachineROMConfig, error) {
	config := ZX81MachineROMConfig{
		Python: strings.TrimSpace(raw.Python), Script: strings.TrimSpace(raw.Script),
		Image: strings.TrimSpace(raw.Image), MistralCV: strings.TrimSpace(raw.MistralCV),
	}
	if config.Script == "" && config.Image == "" && config.MistralCV == "" && config.Python == "" {
		return ZX81MachineROMConfig{}, nil
	}
	for _, path := range []string{config.Script, config.Image, config.MistralCV} {
		if !filepath.IsAbs(path) || filepath.Clean(path) != path {
			return ZX81MachineROMConfig{}, fmt.Errorf("zx81_machine_rom script, image, and mistral_cv must be clean absolute paths")
		}
	}
	if config.Python != "" && (!filepath.IsAbs(config.Python) || filepath.Clean(config.Python) != config.Python) {
		return ZX81MachineROMConfig{}, fmt.Errorf("zx81_machine_rom python must be a clean absolute path")
	}
	return config, nil
}

func normalizeHTTPOrigin(raw string) (string, error) {
	baseURL, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("base_url: %w", err)
	}
	if baseURL.Scheme != "http" || baseURL.Hostname() == "" || baseURL.User != nil || baseURL.RawQuery != "" || baseURL.ForceQuery || baseURL.Fragment != "" || strings.Contains(raw, "#") || (baseURL.Path != "" && baseURL.Path != "/") {
		return "", fmt.Errorf("base_url must be an HTTP origin without credentials, path, query, or fragment")
	}
	baseURL.Path = ""
	return baseURL.String(), nil
}

func positiveDuration(name string, seconds int64) (time.Duration, error) {
	maxSeconds := int64(time.Duration(1<<63-1) / time.Second)
	if seconds <= 0 || seconds > maxSeconds {
		return 0, fmt.Errorf("%s must fit a positive time.Duration", name)
	}
	return time.Duration(seconds) * time.Second, nil
}

func normalizeLibraries(raw []fileLibrary) ([]catalog.Root, error) {
	libraries := make([]catalog.Root, 0, len(raw))
	ids := make(map[string]struct{}, len(raw))
	roots := make(map[string]struct{}, len(raw))
	for _, library := range raw {
		if library.ID == catalog.BuiltinLibraryID || library.System == protocol.SystemPong {
			return nil, fmt.Errorf("Pong is built in and cannot have a library root")
		}
		if err := protocol.ValidateGameID(library.ID); err != nil {
			return nil, fmt.Errorf("library id: %w", err)
		}
		if _, duplicate := ids[library.ID]; duplicate {
			return nil, fmt.Errorf("duplicate library id %q", library.ID)
		}
		if err := catalog.ValidatePlatform(library.System); err != nil {
			return nil, fmt.Errorf("library %q: %w", library.ID, err)
		}
		root, err := normalizeRoot(library.Root)
		if err != nil {
			return nil, fmt.Errorf("library %q root: %w", library.ID, err)
		}
		if _, duplicate := roots[root]; duplicate {
			return nil, fmt.Errorf("duplicate library root %q", root)
		}
		ids[library.ID] = struct{}{}
		roots[root] = struct{}{}
		libraries = append(libraries, catalog.Root{ID: library.ID, System: library.System, Path: root})
	}
	return libraries, nil
}

// maxFolderWatchSeconds keeps the interval a valid time.Duration.
const maxFolderWatchSeconds = int64(24 * time.Hour / time.Second)

func folderWatchFrom(raw *fileLibrarySettings) (FolderWatchConfig, error) {
	if raw == nil || raw.FolderWatchSeconds == nil {
		return FolderWatchConfig{}, nil
	}
	seconds := *raw.FolderWatchSeconds
	if seconds < 0 || seconds > maxFolderWatchSeconds {
		return FolderWatchConfig{}, fmt.Errorf("library folder_watch_seconds must be 0 to %d", maxFolderWatchSeconds)
	}
	if seconds == 0 {
		return FolderWatchConfig{Off: true}, nil
	}
	return FolderWatchConfig{Interval: time.Duration(seconds) * time.Second}, nil
}

func corePackagesFrom(raw *fileCorePackages) CorePackagesConfig {
	if raw == nil {
		return CorePackagesConfig{}
	}
	return CorePackagesConfig{Kit: raw.Kit}
}

// normalizeFirmware accepts a clean absolute bundled_dir. The directory may
// be missing: a host then has no bundled firmware.
func normalizeFirmware(raw *fileFirmware) (FirmwareConfig, error) {
	if raw == nil {
		return FirmwareConfig{}, nil
	}
	if raw.BundledDir != "" && (!filepath.IsAbs(raw.BundledDir) || filepath.Clean(raw.BundledDir) != raw.BundledDir) {
		return FirmwareConfig{}, fmt.Errorf("firmware bundled_dir must be a clean absolute path")
	}
	if raw.CatalogDir != "" && (!filepath.IsAbs(raw.CatalogDir) || filepath.Clean(raw.CatalogDir) != raw.CatalogDir) {
		return FirmwareConfig{}, fmt.Errorf("firmware catalog_dir must be a clean absolute path")
	}
	if path := raw.PceCDSystemCard; path != "" && (!filepath.IsAbs(path) || filepath.Clean(path) != path) {
		return FirmwareConfig{}, fmt.Errorf("firmware pce_cd_system_card must be a clean absolute path")
	}
	if path := raw.MegaCDBIOS; path != "" && (!filepath.IsAbs(path) || filepath.Clean(path) != path) {
		return FirmwareConfig{}, fmt.Errorf("firmware mega_cd_bios must be a clean absolute path")
	}
	if path := raw.NeoGeoBIOS; path != "" && (!filepath.IsAbs(path) || filepath.Clean(path) != path) {
		return FirmwareConfig{}, fmt.Errorf("firmware neogeo_bios must be a clean absolute path")
	}
	if path := raw.N64Boot; path != "" && (!filepath.IsAbs(path) || filepath.Clean(path) != path) {
		return FirmwareConfig{}, fmt.Errorf("firmware n64_boot must be a clean absolute path")
	}
	if path := raw.NDSSystemDir; path != "" && (!filepath.IsAbs(path) || filepath.Clean(path) != path) {
		return FirmwareConfig{}, fmt.Errorf("firmware nds_system_dir must be a clean absolute path")
	}
	if raw.DreamcastBIOS == "" && raw.DreamcastFlash != "" {
		return FirmwareConfig{}, fmt.Errorf("firmware dreamcast_flash requires dreamcast_bios")
	}
	for _, path := range []string{raw.DreamcastBIOS, raw.DreamcastFlash} {
		if path != "" && (!filepath.IsAbs(path) || filepath.Clean(path) != path) {
			return FirmwareConfig{}, fmt.Errorf("Dreamcast firmware must use clean absolute paths")
		}
	}
	if path := raw.PsxBIOS; path != "" && (!filepath.IsAbs(path) || filepath.Clean(path) != path) {
		return FirmwareConfig{}, fmt.Errorf("firmware psx_bios must be a clean absolute path")
	}
	var mister map[string]string
	for id, path := range raw.Mister {
		if !validMisterFirmwareID(id) {
			return FirmwareConfig{}, fmt.Errorf("firmware mister.%s is not a valid firmware slot identifier", id)
		}
		if !filepath.IsAbs(path) || filepath.Clean(path) != path {
			return FirmwareConfig{}, fmt.Errorf("firmware mister.%s must be a clean absolute path", id)
		}
		if mister == nil {
			mister = make(map[string]string, len(raw.Mister))
		}
		mister[id] = path
	}
	return FirmwareConfig{BundledDir: raw.BundledDir, CatalogDir: raw.CatalogDir, PceCDSystemCard: raw.PceCDSystemCard,
		MegaCDBIOS: raw.MegaCDBIOS, NeoGeoBIOS: raw.NeoGeoBIOS, N64Boot: raw.N64Boot, PsxBIOS: raw.PsxBIOS, DreamcastBIOS: raw.DreamcastBIOS, DreamcastFlash: raw.DreamcastFlash,
		NDSSystemDir: raw.NDSSystemDir, Mister: mister}, nil
}

func normalizeMidi(raw *fileMidi) (MidiConfig, error) {
	if raw == nil {
		return MidiConfig{Enabled: true}, nil
	}
	enabled := true
	if raw.Enabled != nil {
		enabled = *raw.Enabled
	}
	path := strings.TrimSpace(raw.SoundFont)
	if path != "" && (!filepath.IsAbs(path) || filepath.Clean(path) != path) {
		return MidiConfig{}, fmt.Errorf("midi soundfont must be a clean absolute path")
	}
	return MidiConfig{SoundFont: path, Enabled: enabled}, nil
}

func normalizeNet(raw *fileNet) (protocol.NetSettings, error) {
	if raw == nil {
		return protocol.NetSettings{Mode: "off"}, nil
	}
	return (protocol.NetSettings{
		Mode:       raw.Mode,
		Remote:     raw.Remote,
		ListenPort: raw.ListenPort,
		Mac:        raw.Mac,
	}).Normalized()
}

func normalizeSerial(raw *fileSerial) (protocol.SerialSettings, error) {
	if raw == nil {
		return protocol.SerialSettings{Mode: "off"}, nil
	}
	return (protocol.SerialSettings{
		Mode:       raw.Mode,
		Remote:     raw.Remote,
		ListenPort: raw.ListenPort,
		TurboBaud:  raw.TurboBaud,
	}).Normalized()
}

func normalizeLibraryMedia(raw []fileLibraryMedia) ([]librarymedia.Root, error) {
	roots := make([]librarymedia.Root, 0, len(raw))
	ids := make(map[string]struct{}, len(raw))
	paths := make(map[string]struct{}, len(raw))
	for _, entry := range raw {
		if err := protocol.ValidateGameID(entry.ID); err != nil {
			return nil, fmt.Errorf("library_media id: %w", err)
		}
		if _, duplicate := ids[entry.ID]; duplicate {
			return nil, fmt.Errorf("duplicate library_media id %q", entry.ID)
		}
		root, err := normalizeRoot(entry.Root)
		if err != nil {
			return nil, fmt.Errorf("library_media %q root: %w", entry.ID, err)
		}
		if _, duplicate := paths[root]; duplicate {
			return nil, fmt.Errorf("duplicate library_media root %q", root)
		}
		ids[entry.ID] = struct{}{}
		paths[root] = struct{}{}
		roots = append(roots, librarymedia.Root{ID: entry.ID, Path: root})
	}
	return roots, nil
}

func normalizeLibrarySettings(raw *fileLibrarySettings) (LibraryConfig, error) {
	if raw == nil {
		return NormalizeLibraryConfig(LibraryConfig{})
	}
	if raw.AttractIdleSeconds < 0 {
		return LibraryConfig{}, fmt.Errorf("library attract_idle_seconds must not be negative")
	}
	return NormalizeLibraryConfig(LibraryConfig{
		AttractIdleSeconds: int(raw.AttractIdleSeconds),
		PreferredRegions:   raw.PreferredRegions,
		VideoProfile:       raw.VideoProfile,
	})
}

// MaxAttractIdleSeconds is the largest idle that converts to a millisecond
// timer delay without overflowing a signed 32-bit setTimeout argument.
const MaxAttractIdleSeconds = 2147483

// NormalizeLibraryConfig applies the same attract-idle and preferred-region
// rules as config.toml [library], without reading or writing that file.
func NormalizeLibraryConfig(raw LibraryConfig) (LibraryConfig, error) {
	profile := raw.VideoProfile
	if profile == "" {
		profile = "direct"
	}
	if !catalog.ValidVideoProfile(profile) {
		return LibraryConfig{}, fmt.Errorf("library video_profile must be direct or scanlines")
	}
	if raw.AttractIdleSeconds < 0 {
		return LibraryConfig{}, fmt.Errorf("library attract_idle_seconds must not be negative")
	}
	seconds := raw.AttractIdleSeconds
	if seconds == 0 {
		seconds = 60
	}
	if seconds > MaxAttractIdleSeconds {
		seconds = MaxAttractIdleSeconds
	}
	preferred := append([]string(nil), raw.PreferredRegions...)
	if len(preferred) == 0 {
		preferred = append([]string(nil), catalog.DefaultPreferredRegions...)
	}
	seen := make(map[string]struct{}, len(preferred))
	normalized := make([]string, 0, len(preferred))
	for _, region := range preferred {
		mapped := strings.TrimSpace(strings.ToLower(region))
		if mapped == "" {
			return LibraryConfig{}, fmt.Errorf("library preferred_regions must not contain empty values")
		}
		if _, ok := seen[mapped]; ok {
			return LibraryConfig{}, fmt.Errorf("library preferred_regions contains duplicate %q", mapped)
		}
		seen[mapped] = struct{}{}
		normalized = append(normalized, mapped)
	}
	libraries, err := normalizeCatalogRoots(raw.Libraries)
	if err != nil {
		return LibraryConfig{}, err
	}
	targets, selectedTarget, err := normalizeTargets(raw.Targets, raw.SelectedTarget)
	if err != nil {
		return LibraryConfig{}, err
	}
	return LibraryConfig{
		AttractIdleSeconds: seconds,
		PreferredRegions:   normalized,
		VideoProfile:       profile,
		Libraries:          libraries,
		Targets:            targets,
		SelectedTarget:     selectedTarget,
		WatchRoot:          strings.TrimSpace(raw.WatchRoot),
	}, nil
}
