//go:build !wasip1 && !tamago

package tenfoot

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/catalogmanager"
	"github.com/fes-system/fes/sources/software/internal/kitdev"
	"github.com/fes-system/fes/sources/software/internal/kitquiet"
	"github.com/fes-system/fes/sources/software/internal/systems"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/ui/rooms"
)

type catalogSourceFileEntry struct {
	ID           string            `json:"id"`
	Label        string            `json:"label,omitempty"`
	BaseURL      string            `json:"base_url,omitempty"`
	ChannelURLs  map[string]string `json:"channel_urls,omitempty"`
	Channel      string            `json:"channel,omitempty"`
	PublicKeyHex string            `json:"public_key_hex,omitempty"`
	Official     bool              `json:"official"`
	Enabled      bool              `json:"enabled"`
}

type hostCoreInstaller struct {
	client *hostclient.Client
}

func (h hostCoreInstaller) InstallAndSelect(ctx context.Context, coreID string, archive []byte, inspection corepackage.Inspection, videoParts []corepackage.FactoryVideoPart) error {
	if h.client == nil {
		return errors.New("host client unavailable")
	}
	parts := make([]hostclient.CoreVideoPartArchive, 0, len(videoParts))
	for _, vp := range videoParts {
		parts = append(parts, hostclient.CoreVideoPartArchive{
			Profile: vp.Reference.Profile,
			Archive: vp.Archive,
		})
	}
	installed, err := h.client.ImportCorePackageWithVideoParts(ctx, archive, parts)
	if err != nil {
		return err
	}
	if installed.PackageID != inspection.PackageID {
		return fmt.Errorf("catalog install: installed package %q does not match %q", installed.PackageID, inspection.PackageID)
	}
	_, err = h.client.SelectTargetCorePackage(ctx, coreID, installed.PackageID)
	return err
}

func (a *App) configureCatalogService(opts Options) {
	if a == nil {
		return
	}
	prefs := strings.TrimSpace(opts.prefsPath())
	sourcesPath := strings.TrimSpace(opts.CatalogSourcesPath)
	if sourcesPath == "" {
		sourcesPath = strings.TrimSpace(os.Getenv("FOGCAST_CATALOG_SOURCES"))
	}
	if sourcesPath == "" && prefs != "" {
		sourcesPath = filepath.Join(filepath.Dir(prefs), "catalog-sources.json")
	}
	cacheDir := strings.TrimSpace(opts.CatalogCacheDir)
	if cacheDir == "" {
		cacheDir = strings.TrimSpace(os.Getenv("FOGCAST_CATALOG_CACHE"))
	}
	if cacheDir == "" && prefs != "" {
		cacheDir = filepath.Join(filepath.Dir(prefs), "catalog-cache")
	}
	if cacheDir != "" {
		a.SetThumbCache(corecatalog.NewThumbnailCache(cacheDir, 0))
	}
	sources, err := loadCatalogSources(sourcesPath, opts.UpdateChannel)
	if err != nil {
		fmt.Fprintf(os.Stderr, "tenfoot: catalog sources %s: %v\n", sourcesPath, err)
	}
	var hc *hostclient.Client
	if a.client != nil {
		hc = a.client.Client
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = 15 * time.Second
	// Kit software comes from the catalog only where the kit's software
	// supervisor manages this launcher; elsewhere there is nothing to switch.
	var kitSoftware catalogmanager.SoftwareKit
	var osImages catalogmanager.OSImageKit
	var firmware catalogmanager.FirmwareKit
	var starterGames catalogmanager.StarterGameKit
	osImageDir := ""
	if a.managedKitSoftware && hc != nil {
		kitSoftware = hc
		// A kit's host keeps catalog firmware on its data partition.
		firmware = hc
		// Starter games go in the kit's own games folders.
		starterGames = hc
		// The OS image streams into the kit's release store; the cache
		// directory keeps only the record of images the kit has tried.
		if cacheDir != "" {
			osImages = hc
			osImageDir = filepath.Join(cacheDir, "os-images")
		}
	}
	mgr, err := catalogmanager.New(catalogmanager.Config{
		Remote: &corecatalog.RemoteClient{
			HTTPClient:     &http.Client{Transport: transport, Timeout: 15 * time.Second},
			BlobHTTPClient: &http.Client{Transport: transport},
			CacheDir:       cacheDir,
		},
		Cores:        hostCoreInstaller{client: hc},
		CoreInfo:     a.coreInfo,
		RoomsDir:     opts.RoomsDir,
		ThemesDir:    opts.ThemesDir,
		Sources:      sources,
		Software:     kitSoftware,
		OSImages:     osImages,
		OSImageDir:   osImageDir,
		Firmware:     firmware,
		StarterGames: starterGames,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "tenfoot: catalog manager: %v\n", err)
		return
	}

	adapter := &catalogmanager.RoomsAdapter{
		Manager: mgr,
		Capabilities: func(ctx context.Context) (corecatalog.RuntimeCapabilities, error) {
			if a.client == nil {
				return corecatalog.RuntimeCapabilities{}, errors.New("host client unavailable")
			}
			live, err := a.client.TargetCapabilities(ctx)
			if err != nil {
				return corecatalog.RuntimeCapabilities{}, err
			}
			abis := make([]corecatalog.RuntimeABI, 0, len(live.ABIs))
			for _, abi := range live.ABIs {
				seenIfaces := make(map[corecatalog.InterfaceContract]bool, len(abi.Interfaces))
				ifaces := make([]corecatalog.InterfaceContract, 0, len(abi.Interfaces))
				for _, iface := range abi.Interfaces {
					if iface.ID == "" {
						continue
					}
					contract := corecatalog.InterfaceContract{
						ID:    iface.ID,
						Major: int64(iface.Major),
						Minor: int64(iface.Minor),
					}
					if !seenIfaces[contract] {
						seenIfaces[contract] = true
						ifaces = append(ifaces, contract)
					}
				}
				abis = append(abis, corecatalog.RuntimeABI{
					ID:         abi.ID,
					Major:      int64(abi.Major),
					Minor:      int64(abi.Minor),
					Interfaces: ifaces,
				})
			}
			return corecatalog.RuntimeCapabilities{
				Platform:            live.Platform,
				ProgrammingProfiles: live.ProgrammingProfiles,
				ABIs:                abis,
			}, nil
		},
		InstalledCores: func(ctx context.Context) (map[string]string, error) {
			out := map[string]string{}
			if a.client == nil {
				return out, nil
			}
			inv, err := a.client.TargetCorePackages(ctx)
			if err != nil {
				return nil, err
			}
			for _, pkg := range inv.Packages {
				if pkg.Descriptor.Core.ID != "" && pkg.PackageID != "" {
					out[pkg.Descriptor.Core.ID] = pkg.PackageID
				}
			}
			for _, sel := range inv.Selections {
				if sel.CoreID != "" && sel.PackageID != "" {
					out[sel.CoreID] = sel.PackageID
				}
			}
			return out, nil
		},
		RemoveCoreByID: func(ctx context.Context, coreID string) error {
			coreID = strings.TrimSpace(coreID)
			if coreID == "" {
				return errors.New("core ID is required")
			}
			if a.client == nil {
				return errors.New("host client unavailable")
			}
			inv, err := a.client.TargetCorePackages(ctx)
			if err != nil {
				return err
			}
			selectedPackageID := ""
			for _, sel := range inv.Selections {
				if sel.CoreID == coreID {
					selectedPackageID = sel.PackageID
					break
				}
			}
			seenPkgs := make(map[string]bool)
			pkgIDs := make([]string, 0)
			if selectedPackageID != "" {
				seenPkgs[selectedPackageID] = true
				pkgIDs = append(pkgIDs, selectedPackageID)
			}
			for _, pkg := range inv.Packages {
				if pkg.Descriptor.Core.ID == coreID && pkg.PackageID != "" && !seenPkgs[pkg.PackageID] {
					seenPkgs[pkg.PackageID] = true
					pkgIDs = append(pkgIDs, pkg.PackageID)
				}
			}
			if selectedPackageID == "" && len(pkgIDs) == 0 {
				return fmt.Errorf("core %q is not installed on target", coreID)
			}
			if selectedPackageID != "" {
				res, err := a.client.DeselectTargetCorePackage(ctx, coreID, selectedPackageID)
				if err != nil {
					return err
				}
				if !res.Removed {
					return fmt.Errorf("core %q was not deselected on target", coreID)
				}
			}
			var firstErr error
			if a.coreInfo != nil {
				firstErr = a.coreInfo.Uninstalled(coreID)
			}
			for _, pkgID := range pkgIDs {
				err := a.client.RemoveTargetCorePackage(ctx, pkgID)
				if err == nil {
					continue
				}
				var httpErr *hostclient.HTTPStatusError
				if errors.As(err, &httpErr) {
					switch httpErr.Code {
					case string(protocol.CodeCorePackageNotFound):
						continue
					case string(protocol.CodeCorePackageInUse):
						if firstErr == nil {
							firstErr = fmt.Errorf("core deselected; stop the running core and retry removal: %w", err)
						}
						continue
					}
				}
				if firstErr == nil {
					firstErr = err
				}
			}
			return firstErr
		},
		ActiveThemeName: func() string {
			a.mu.Lock()
			defer a.mu.Unlock()
			if spec := strings.TrimSpace(a.themeSpec); spec != "" {
				return spec
			}
			return a.theme.Name
		},
		ApplyThemeByName: func(name string) error {
			spec := strings.TrimSpace(name)
			if spec == "" {
				return errors.New("theme name is required")
			}
			a.mu.Lock()
			th, err := a.resolveThemeLocked(spec)
			if err != nil {
				a.mu.Unlock()
				return err
			}
			a.applyThemePreviewLocked(th, spec, a.clockNowLocked())
			a.mu.Unlock()
			return nil
		},
		ActiveRoomID: func() string {
			a.mu.Lock()
			defer a.mu.Unlock()
			if a.room == nil {
				return ""
			}
			return a.room.ID()
		},
	}
	if a.client != nil && !a.client.paired {
		searchOverrides := append([]string(nil), opts.CatalogFolderSearchRoots...)
		adapter.DetectFolders = func(ctx context.Context, system string, suggested []string, extensions []string) ([]rooms.CatalogFolderMatch, error) {
			return a.detectSuggestedCoreFolders(ctx, system, suggested, extensions, searchOverrides)
		}
		if opts.KitHost {
			adapter.DetectFolders = func(ctx context.Context, system string, _, _ []string) ([]rooms.CatalogFolderMatch, error) {
				return a.placedCoreFolders(ctx, system)
			}
		}
		adapter.AddFolder = func(ctx context.Context, system, path string) error {
			return a.addSuggestedCoreFolder(ctx, system, path)
		}
	}

	a.SetCatalogService(adapter)
	stopBackfill := func() {}
	if a.coreInfo != nil {
		stopBackfill = a.startCoreInfoBackfill(adapter, opts.KitHost)
	}
	sourcesSvc := &catalogSourcesAdapter{
		mgr:         mgr,
		sourcesPath: sourcesPath,
		defaultChannel: func() string {
			a.mu.Lock()
			defer a.mu.Unlock()
			return normalizeUpdateChannel(a.updateChannel)
		},
	}
	a.SetCatalogSourcesService(sourcesSvc)
	stopKitSoftware := func() {}
	if kitSoftware != nil {
		updater := &launcherKitSoftware{updater: catalogmanager.SoftwareUpdater{Manager: mgr}}
		var kitSoftwareCtx context.Context
		kitSoftwareCtx, stopKitSoftware = context.WithCancel(context.Background())
		go updater.followChannel(kitSoftwareCtx)
		a.mu.Lock()
		a.kitSoftware = updater
		a.noteRunningReleaseLocked(os.Getenv("FES_SOFTWARE_BUNDLE_ID"), os.Getenv("FES_SOFTWARE_BASE_IDENTITY"))
		a.mu.Unlock()
	}
	stopOSImage := func() {}
	if osImages != nil {
		follower := &launcherOSImage{mgr: mgr, idle: a.osImageIdleFor}
		var osImageCtx context.Context
		osImageCtx, stopOSImage = context.WithCancel(context.Background())
		go follower.followChannel(osImageCtx)
		a.SetOSImageService(follower)
	}
	stopContentSystems := func() {}
	if a.managedKitSoftware && hc != nil {
		// The games page offers only the systems the installed cores play.
		var contentCtx context.Context
		contentCtx, stopContentSystems = context.WithCancel(context.Background())
		go a.followContentPageSystems(contentCtx, hc)
	}
	a.mu.Lock()
	a.catalogClose = func() error {
		stopBackfill()
		stopKitSoftware()
		stopOSImage()
		stopContentSystems()
		return mgr.Close()
	}
	a.catalogSetChannel = sourcesSvc.SetChannel
	a.mu.Unlock()
}

type catalogSourcesAdapter struct {
	mu             sync.Mutex
	mgr            *catalogmanager.Manager
	sourcesPath    string
	defaultChannel func() string
}

func (c *catalogSourcesAdapter) ListSources() []CatalogSourceInfo {
	if c == nil || c.mgr == nil {
		return nil
	}
	states := c.mgr.Sources()
	out := make([]CatalogSourceInfo, 0, len(states))
	for _, st := range states {
		out = append(out, CatalogSourceInfo{
			ID:           st.Source.ID,
			Label:        st.Source.Label,
			BaseURL:      st.Source.BaseURL,
			Channel:      st.Source.Channel,
			PublicKeyHex: hex.EncodeToString(st.Source.PublicKey),
			Official:     st.Source.Official,
			Enabled:      st.Source.Enabled,
			Error:        st.Error,
		})
	}
	return out
}

func (c *catalogSourcesAdapter) AddSource(info CatalogSourceInfo) error {
	if c == nil || c.mgr == nil {
		return errors.New("catalog manager unavailable")
	}
	keyBytes, err := hex.DecodeString(strings.TrimSpace(info.PublicKeyHex))
	if err != nil || len(keyBytes) != ed25519.PublicKeySize {
		return errors.New("public key must be 64 hexadecimal characters")
	}
	ch := strings.TrimSpace(info.Channel)
	if ch == "" && c.defaultChannel != nil {
		ch = c.defaultChannel()
	}
	src := corecatalog.Source{
		ID:        strings.TrimSpace(info.ID),
		Label:     strings.TrimSpace(info.Label),
		BaseURL:   strings.TrimSpace(info.BaseURL),
		Channel:   ch,
		PublicKey: ed25519.PublicKey(keyBytes),
		Official:  false,
		Enabled:   info.Enabled,
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.mgr.AddSource(src); err != nil {
		return err
	}
	if err := c.persistLocked(); err != nil {
		_ = c.mgr.RemoveSource(src.ID)
		return err
	}
	return nil
}

func (c *catalogSourcesAdapter) SetSourceEnabled(id string, enabled bool) error {
	if c == nil || c.mgr == nil {
		return errors.New("catalog manager unavailable")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	prev := !enabled
	havePrev := false
	for _, st := range c.mgr.Sources() {
		if st.Source.ID == strings.TrimSpace(id) {
			prev = st.Source.Enabled
			havePrev = true
			break
		}
	}
	if err := c.mgr.SetSourceEnabled(id, enabled); err != nil {
		return err
	}
	if err := c.persistLocked(); err != nil && havePrev {
		_ = c.mgr.SetSourceEnabled(id, prev)
		return err
	}
	return nil
}

func (c *catalogSourcesAdapter) RemoveSource(id string) error {
	if c == nil || c.mgr == nil {
		return errors.New("catalog manager unavailable")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	var prev *corecatalog.Source
	for _, st := range c.mgr.Sources() {
		if st.Source.ID == strings.TrimSpace(id) {
			cp := st.Source
			prev = &cp
			break
		}
	}
	if err := c.mgr.RemoveSource(id); err != nil {
		return err
	}
	if err := c.persistLocked(); err != nil {
		if prev != nil && !prev.Official {
			_ = c.mgr.AddSource(*prev)
		}
		return err
	}
	return nil
}

func (c *catalogSourcesAdapter) SetChannel(channel string) {
	if c == nil || c.mgr == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.mgr.SetChannel(channel)
	if strings.TrimSpace(c.sourcesPath) != "" {
		if _, err := os.Stat(c.sourcesPath); err == nil {
			if err := c.persistLocked(); err != nil {
				fmt.Fprintf(os.Stderr, "tenfoot: save catalog sources %s: %v\n", c.sourcesPath, err)
			}
		}
	}
}

func (c *catalogSourcesAdapter) persistLocked() error {
	if strings.TrimSpace(c.sourcesPath) == "" {
		return nil
	}
	return saveCatalogSources(c.sourcesPath, c.mgr.Sources())
}

// placedCoreFolders is a system's folders in the games places. The host
// knows them already, so no disk or share is read for it. One that is not in
// the library is one the player took out.
func (a *App) placedCoreFolders(ctx context.Context, system string) ([]rooms.CatalogFolderMatch, error) {
	places, err := a.client.GamesPlaces(ctx)
	if err != nil {
		return nil, err
	}
	var out []rooms.CatalogFolderMatch
	for _, place := range places.Places {
		for _, match := range place.Systems {
			if match.System != system || match.Files == 0 {
				continue
			}
			path := filepath.Join(place.Path, filepath.FromSlash(match.Path))
			out = append(out, rooms.CatalogFolderMatch{Path: path, Label: settingsFolderPlace(path), System: system,
				GameCount: match.Files, AlreadyAdded: match.RootID != ""})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].GameCount > out[j].GameCount })
	return out, nil
}

func (a *App) detectSuggestedCoreFolders(ctx context.Context, system string, suggested []string, extensions []string, searchOverrides []string) ([]rooms.CatalogFolderMatch, error) {
	if a == nil || a.client == nil || a.client.paired {
		return nil, nil
	}
	settings, err := a.client.LibrarySettings(ctx)
	if err != nil {
		a.mu.Lock()
		settings = a.hostSettings
		a.mu.Unlock()
	}
	roots := searchOverrides
	if len(roots) == 0 {
		roots = defaultCatalogFolderSearchRoots(settings.Libraries)
	}
	configured := make(map[string]struct{})
	for _, lib := range settings.Libraries {
		if strings.EqualFold(strings.TrimSpace(lib.System), strings.TrimSpace(system)) && strings.TrimSpace(lib.Root) != "" {
			configured[canonicalFolderPath(lib.Root)] = struct{}{}
		}
	}

	seenPaths := make(map[string]struct{})
	var out []rooms.CatalogFolderMatch
	for _, root := range roots {
		cleanRoot := filepath.Clean(strings.TrimSpace(root))
		if cleanRoot == "" || cleanRoot == "." || pickerSkipsPath(cleanRoot) {
			continue
		}
		matches := systems.MatchSuggestedFolders(cleanRoot, protocol.System(system), suggested, extensions, 500)
		rootBase := filepath.Base(cleanRoot)
		for _, m := range matches {
			if m.GameCount <= 0 {
				continue
			}
			canon := canonicalFolderPath(m.Path)
			if _, dup := seenPaths[canon]; dup {
				continue
			}
			seenPaths[canon] = struct{}{}
			label := m.RelPath
			if rootBase != "" && rootBase != "." && rootBase != "/" {
				label = rootBase + "/" + m.RelPath
			}
			_, alreadyAdded := configured[canon]
			out = append(out, rooms.CatalogFolderMatch{
				Path:         m.Path,
				Label:        label,
				System:       system,
				GameCount:    m.GameCount,
				AlreadyAdded: alreadyAdded,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].AlreadyAdded != out[j].AlreadyAdded {
			return !out[i].AlreadyAdded
		}
		if out[i].GameCount != out[j].GameCount {
			return out[i].GameCount > out[j].GameCount
		}
		if out[i].Label != out[j].Label {
			return out[i].Label < out[j].Label
		}
		return out[i].Path < out[j].Path
	})
	return out, nil
}

func (a *App) addSuggestedCoreFolder(ctx context.Context, system, path string) error {
	if a == nil || a.client == nil || a.client.paired {
		return errors.New("folder onboarding is not available in paired mode")
	}
	system = strings.TrimSpace(system)
	cleanPath := filepath.Clean(strings.TrimSpace(path))
	if system == "" || cleanPath == "" || cleanPath == "." {
		return errors.New("system and folder path are required")
	}
	info, err := os.Stat(cleanPath)
	if err != nil || !info.IsDir() {
		return fmt.Errorf("folder %q does not exist or is not a directory", cleanPath)
	}
	updated, err := a.client.PatchLibrarySettings(ctx, hostclient.LibrarySettingsPatch{
		AddLibrary: &hostclient.LibraryAddition{
			System: system,
			Root:   cleanPath,
		},
		// Answer once saved: the scan of a big share takes minutes.
		ScanInBackground: true,
	})
	if err != nil {
		return err
	}
	a.mu.Lock()
	a.hostSettings = updated
	a.settingsWriteGen++
	if !a.settingsLibrariesDirty {
		a.settingsDraftLibraries = cloneLibraryRoots(updated.Libraries)
	}
	a.status = fmt.Sprintf("Scanning %s folder", system)
	a.mu.Unlock()
	return nil
}

func defaultCatalogFolderSearchRoots(libraries []hostclient.LibraryRoot) []string {
	var roots []string
	seen := make(map[string]struct{})
	addRoot := func(dir string) {
		clean := filepath.Clean(strings.TrimSpace(dir))
		if clean == "" || clean == "." || clean == "/" || pickerSkipsPath(clean) {
			return
		}
		if _, ok := seen[clean]; ok {
			return
		}
		info, err := os.Stat(clean)
		if err != nil || !info.IsDir() {
			return
		}
		seen[clean] = struct{}{}
		roots = append(roots, clean)
	}

	for _, lib := range libraries {
		if strings.TrimSpace(lib.Root) == "" {
			continue
		}
		parent := filepath.Dir(filepath.Clean(lib.Root))
		addRoot(parent)
		if strings.EqualFold(filepath.Base(parent), "games") {
			addRoot(filepath.Dir(parent))
		}
	}
	if home, err := os.UserHomeDir(); err == nil {
		addRoot(home)
	}
	for _, mountBase := range []string{"/Volumes", "/media", "/run/media"} {
		entries, err := os.ReadDir(mountBase)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.Type()&os.ModeSymlink != 0 || !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
				continue
			}
			sub := filepath.Join(mountBase, e.Name())
			addRoot(sub)
			if mountBase == "/media" || mountBase == "/run/media" {
				nested, err := os.ReadDir(sub)
				if err != nil {
					continue
				}
				for _, ne := range nested {
					if ne.Type()&os.ModeSymlink != 0 || !ne.IsDir() || strings.HasPrefix(ne.Name(), ".") {
						continue
					}
					addRoot(filepath.Join(sub, ne.Name()))
				}
			}
		}
	}
	return roots
}

func canonicalFolderPath(p string) string {
	clean := filepath.Clean(strings.TrimSpace(p))
	if clean == "" || clean == "." {
		return clean
	}
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		return filepath.Clean(resolved)
	}
	return clean
}

func isDefaultOfficialSource(s corecatalog.Source) bool {
	def := corecatalog.DefaultOfficialSource(s.Channel)
	if strings.TrimSpace(s.ID) != corecatalog.OfficialSourceID || !s.Official {
		return false
	}
	if strings.TrimSpace(s.BaseURL) != def.BaseURL || !bytes.Equal(s.PublicKey, def.PublicKey) ||
		!slices.Equal(s.DelegatedChannels, def.DelegatedChannels) {
		return false
	}
	if len(s.ChannelURLs) != len(def.ChannelURLs) {
		return false
	}
	for k, v := range def.ChannelURLs {
		if s.ChannelURLs[k] != v {
			return false
		}
	}
	return true
}

// loadCatalogSources reads the saved sources. The built-in sources are always
// there: the file holds only whether each is on.
func loadCatalogSources(path, defaultChannel string) ([]corecatalog.Source, error) {
	experimental := corecatalog.ExperimentalSource()
	sources, err := loadOtherCatalogSources(path, defaultChannel, &experimental)
	return append(sources, experimental), err
}

func loadOtherCatalogSources(path, defaultChannel string, experimental *corecatalog.Source) ([]corecatalog.Source, error) {
	chFallback := normalizeUpdateChannel(defaultChannel)
	official := corecatalog.DefaultOfficialSource(chFallback)
	if strings.TrimSpace(path) == "" {
		return []corecatalog.Source{official}, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []corecatalog.Source{official}, nil
		}
		return []corecatalog.Source{official}, err
	}
	var entries []catalogSourceFileEntry
	if err := json.Unmarshal(raw, &entries); err != nil {
		return []corecatalog.Source{official}, err
	}
	sources := make([]corecatalog.Source, 0, 1+len(entries))
	hasExplicitOfficial := false
	parsed := make([]corecatalog.Source, 0, len(entries))
	for _, entry := range entries {
		entryID := strings.TrimSpace(entry.ID)
		if entryID == corecatalog.ExperimentalSourceID {
			experimental.Enabled = entry.Enabled
			continue
		}
		if entryID == corecatalog.OfficialSourceID || entry.Official {
			if strings.TrimSpace(entry.BaseURL) == "" && strings.TrimSpace(entry.PublicKeyHex) == "" && len(entry.ChannelURLs) == 0 {
				official.Enabled = entry.Enabled
				continue
			}
		}
		keyBytes, err := hex.DecodeString(strings.TrimSpace(entry.PublicKeyHex))
		if err != nil || len(keyBytes) != ed25519.PublicKeySize {
			continue
		}
		ch := strings.TrimSpace(entry.Channel)
		if ch == "" {
			ch = chFallback
		}
		src := corecatalog.Source{
			ID:          entryID,
			Label:       strings.TrimSpace(entry.Label),
			BaseURL:     strings.TrimSpace(entry.BaseURL),
			ChannelURLs: entry.ChannelURLs,
			Channel:     ch,
			PublicKey:   ed25519.PublicKey(keyBytes),
			Official:    entry.Official,
			Enabled:     entry.Enabled,
		}
		if src.ID == corecatalog.OfficialSourceID || src.Official {
			hasExplicitOfficial = true
		}
		parsed = append(parsed, src)
	}
	if !hasExplicitOfficial {
		sources = append(sources, official)
	}
	sources = append(sources, parsed...)
	return sources, nil
}

func saveCatalogSources(path string, states []catalogmanager.SourceState) error {
	path = filepath.Clean(strings.TrimSpace(path))
	if path == "" || path == "." {
		return errors.New("catalog sources path is empty")
	}
	entries := make([]catalogSourceFileEntry, 0, len(states))
	for _, st := range states {
		s := st.Source
		if isDefaultOfficialSource(s) {
			entries = append(entries, catalogSourceFileEntry{
				ID:       corecatalog.OfficialSourceID,
				Official: true,
				Enabled:  s.Enabled,
			})
			continue
		}
		if s.ID == corecatalog.ExperimentalSourceID {
			entries = append(entries, catalogSourceFileEntry{ID: s.ID, Enabled: s.Enabled})
			continue
		}
		entries = append(entries, catalogSourceFileEntry{
			ID:           s.ID,
			Label:        s.Label,
			BaseURL:      s.BaseURL,
			ChannelURLs:  s.ChannelURLs,
			Channel:      s.Channel,
			PublicKeyHex: hex.EncodeToString(s.PublicKey),
			Official:     s.Official,
			Enabled:      s.Enabled,
		})
	}
	raw, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".catalog-sources-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(raw); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

const (
	coreInfoBackfillTimeout = 5 * time.Minute
	coreInfoBackfillRetry   = 5 * time.Second
)

// startCoreInfoBackfill records, in the background, entries for cores
// installed before entries were kept, so release scope is right without first
// opening the catalog room. A kit host's inventory is set up after this, and
// either listing can fail while the target starts, so it retries until it
// answers. The returned stop waits for the last write.
func (a *App) startCoreInfoBackfill(adapter *catalogmanager.RoomsAdapter, kitHost bool) (stop func()) {
	ctx, cancel := context.WithTimeout(context.Background(), coreInfoBackfillTimeout)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer cancel()
		for {
			installed, platform, err := a.installedCoresForCoreInfo(ctx, adapter, kitHost)
			if err == nil {
				adapter.RecordInstalledCores(ctx, installed, platform)
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(coreInfoBackfillRetry):
			}
		}
	}()
	return func() {
		cancel()
		<-done
	}
}

// installedCoresForCoreInfo lists installed cores (core id to package id)
// and the target platform. A kit host reads its own inventory and leaves the
// platform empty, so entries are matched by package id; a paired launcher
// asks the target for both.
func (a *App) installedCoresForCoreInfo(ctx context.Context, adapter *catalogmanager.RoomsAdapter, kitHost bool) (map[string]string, string, error) {
	a.mu.Lock()
	local := a.localCores
	a.mu.Unlock()
	if !kitHost {
		installed, err := adapter.InstalledCores(ctx)
		if err != nil {
			return nil, "", err
		}
		caps, err := adapter.Capabilities(ctx)
		if err != nil {
			return nil, "", err
		}
		return installed, caps.Platform, nil
	}
	if local == nil {
		return nil, "", errors.New("kit inventory unavailable")
	}
	cores, err := local.List(ctx)
	if err != nil {
		return nil, "", err
	}
	out := make(map[string]string, len(cores))
	for _, c := range cores {
		if c.CoreID != "" && c.PackageID != "" {
			out[c.CoreID] = c.PackageID
		}
	}
	return out, "", nil
}

// Kit software follows the channel: a first check soon after start, then
// hourly. Each check installs only an automatic offer (see PlanKitSoftware);
// the supervisor switches at the next idle boundary.
const (
	kitSoftwareFirstCheck = 2 * time.Minute
	kitSoftwareInterval   = time.Hour
	// quietRecheck is when a check put off by a performance test is tried again.
	quietRecheck = time.Minute
)

// poolUpdates is replaced in tests.
var poolUpdates = kitdev.PoolUpdates

type launcherKitSoftware struct {
	updater catalogmanager.SoftwareUpdater
	// tried holds the entries this launcher already installed on its own.
	// A failed automatic install is not repeated until the launcher
	// restarts; Settings can still install it.
	mu    sync.Mutex
	tried map[string]bool
}

func (l *launcherKitSoftware) Offer(ctx context.Context, refresh bool) (kitSoftwareView, error) {
	offer, err := l.updater.Offer(ctx, refresh)
	if err != nil {
		return kitSoftwareView{}, err
	}
	return kitSoftwareView{
		State:          string(offer.State),
		Version:        offer.Entry.Version,
		RunningVersion: offer.RunningVersion,
		Automatic:      offer.Automatic,
		Reason:         offer.Reason,
		Outcome:        offer.Outcome,
	}, nil
}

func (l *launcherKitSoftware) Install(ctx context.Context) error {
	job, err := l.updater.Install(ctx, false)
	if err != nil {
		return err
	}
	return l.wait(ctx, job.ID)
}

// wait follows one job to its end so Settings reports the real outcome.
func (l *launcherKitSoftware) wait(ctx context.Context, id string) error {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		job, ok := l.updater.Manager.Job(id)
		if !ok {
			return errors.New("kit software job disappeared")
		}
		switch job.Phase {
		case catalogmanager.PhaseReady:
			return nil
		case catalogmanager.PhaseFailed, catalogmanager.PhaseCanceled:
			return errors.New(job.Error)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func (l *launcherKitSoftware) followChannel(ctx context.Context) {
	timer := time.NewTimer(kitSoftwareFirstCheck)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		if kitquiet.Job() != "" {
			timer.Reset(quietRecheck)
			continue
		}
		l.checkOnce(ctx)
		timer.Reset(kitSoftwareInterval)
	}
}

func (l *launcherKitSoftware) checkOnce(ctx context.Context) {
	if poolUpdates() {
		return
	}
	offer, err := l.updater.Offer(ctx, true)
	if err != nil {
		fmt.Fprintf(os.Stderr, "tenfoot: kit software check: %v\n", err)
		return
	}
	if offer.State != catalogmanager.SoftwareAvailable {
		return
	}
	if !offer.Automatic {
		fmt.Fprintf(os.Stderr, "tenfoot: kit software %s is available but not installed automatically: %s\n", offer.Entry.Version, offer.Reason)
		return
	}
	l.mu.Lock()
	if l.tried == nil {
		l.tried = make(map[string]bool)
	}
	again := l.tried[offer.Entry.ID]
	l.tried[offer.Entry.ID] = true
	l.mu.Unlock()
	if again {
		return
	}
	job, err := l.updater.Install(ctx, true)
	if err != nil {
		fmt.Fprintf(os.Stderr, "tenfoot: kit software %s: %v\n", offer.Entry.Version, err)
		return
	}
	if err := l.wait(ctx, job.ID); err != nil {
		fmt.Fprintf(os.Stderr, "tenfoot: kit software %s: %v\n", offer.Entry.Version, err)
		return
	}
	fmt.Fprintf(os.Stderr, "tenfoot: kit software %s installed; the kit switches when idle\n", offer.Entry.Version)
}
