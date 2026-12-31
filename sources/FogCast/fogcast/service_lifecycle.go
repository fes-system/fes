package fogcast

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/internal/kitpackages"
	"github.com/fes-system/fes/sources/software/internal/meshpref"
	"github.com/fes-system/fes/sources/software/librarymedia"
	"github.com/fes-system/fes/sources/software/libraryuser"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/romsource"
	"github.com/fes-system/fes/sources/software/targetclient"
)

const catalogCloseScanTimeout = 2 * time.Second

var (
	errCatalogClosing            = errors.New("catalog is closing")
	errFolderWatchRootUnresolved = errors.New("folder watch root is unresolved")
)

func Open(ctx context.Context, paths Paths, httpClient *http.Client) (*Service, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	config, err := LoadConfig(paths.Config)
	if err != nil {
		return nil, errors.New("load FogCast configuration")
	}
	if err := validatePrivateFilePath(paths.Index); err != nil {
		return nil, errors.New("prepare FogCast catalog location")
	}
	if err := ensurePrivateDirectory(filepath.Dir(paths.Index)); err != nil {
		return nil, errors.New("prepare FogCast catalog location")
	}
	store, err := catalog.OpenContext(ctx, paths.Index)
	if err != nil {
		return nil, safeOpenError("open FogCast catalog", err)
	}
	var users *libraryuser.Store
	var media *librarymedia.Index
	fail := func(message string, cause error) (*Service, error) {
		if media != nil {
			_ = media.Close()
			media = nil
		}
		if users != nil {
			_ = users.Close()
			users = nil
		}
		_ = store.Close()
		return nil, safeOpenError(message, cause)
	}
	if err := ensurePrivateRegularFile(paths.Index); err != nil {
		return fail("secure FogCast catalog", err)
	}
	if err := ensurePrivateDirectory(paths.Staging); err != nil {
		return fail("prepare FogCast staging", err)
	}
	scanner := &catalog.Scanner{Store: store, Platforms: catalog.DefaultPlatforms()}
	preparer := &romsource.Preparer{StagingRoot: paths.Staging, MaxBytes: protocol.MaxStreamContentBytes}
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	operationClient := *httpClient
	operationClient.Timeout = 0
	var leaseMu sync.Mutex
	var leases []*targetclient.KitLease
	targetClientFactory := func(target TargetConfig) (serviceClient, error) {
		if !target.Enabled {
			return nil, nil
		}
		baseURL, err := url.Parse(target.Address)
		if err != nil {
			return nil, err
		}
		owner, _ := os.Hostname()
		lease := targetclient.NewKitLease(baseURL, target.Agent, &operationClient, "fogcast@"+owner, "interactive game/development session")
		if config.CorePackages.Kit && target.Name == KitHostTargetName {
			ip := net.ParseIP(baseURL.Hostname())
			if ip == nil || !ip.IsLoopback() {
				return nil, errors.New("kit host target must use a loopback address")
			}
			lease = targetclient.NewLocalKitLease(baseURL, target.Agent, &operationClient)
		}
		leaseMu.Lock()
		leases = append(leases, lease)
		leaseMu.Unlock()
		return targetclient.NewClient(baseURL, target.Agent, &operationClient).WithKitLease(lease), nil
	}
	selectedTarget := targetByName(config.Targets, config.SelectedTarget)
	client, err := targetClientFactory(selectedTarget)
	if err != nil {
		return fail("configure FogCast target", err)
	}
	options := []ServiceOption{WithConfigPath(paths.Config), withTargetClientFactory(targetClientFactory), func(s *Service) {
		s.storageDir = filepath.Dir(paths.Index)
		s.closeKitLeases = func(ctx context.Context) error {
			leaseMu.Lock()
			defer leaseMu.Unlock()
			var errs []error
			for _, lease := range leases {
				errs = append(errs, lease.Close(ctx))
			}
			return errors.Join(errs...)
		}
	}}
	if paths.UserLibrary != "" {
		if err := validatePrivateFilePath(paths.UserLibrary); err != nil {
			return fail("prepare FogCast user library location", err)
		}
		if err := ensurePrivateDirectory(filepath.Dir(paths.UserLibrary)); err != nil {
			return fail("prepare FogCast user library location", err)
		}
		openedUsers, err := libraryuser.OpenContext(ctx, paths.UserLibrary)
		if err != nil {
			return fail("open FogCast user library", err)
		}
		users = openedUsers
		if err := ensurePrivateRegularFile(paths.UserLibrary); err != nil {
			return fail("secure FogCast user library", err)
		}
		options = append(options, WithUserLibrary(users))
	}
	if overlayPath := libraryOverlayPath(paths); overlayPath != "" {
		if err := validatePrivateFilePath(overlayPath); err != nil {
			return fail("prepare FogCast library settings location", err)
		}
		if err := ensurePrivateDirectory(filepath.Dir(overlayPath)); err != nil {
			return fail("prepare FogCast library settings location", err)
		}
		if _, err := os.Lstat(overlayPath); err == nil {
			if err := ensurePrivateRegularFile(overlayPath); err != nil {
				return fail("secure FogCast library settings", err)
			}
		} else if !errors.Is(err, fs.ErrNotExist) {
			return fail("prepare FogCast library settings location", err)
		}
		options = append(options, WithLibraryOverlayPath(overlayPath))
	}
	if paths.MediaIndex != "" && len(config.LibraryMedia) > 0 {
		if err := validatePrivateFilePath(paths.MediaIndex); err != nil {
			return fail("prepare FogCast media index location", err)
		}
		if err := ensurePrivateDirectory(filepath.Dir(paths.MediaIndex)); err != nil {
			return fail("prepare FogCast media index location", err)
		}
		if paths.MediaCache != "" {
			if err := ensurePrivateDirectory(paths.MediaCache); err != nil {
				return fail("prepare FogCast media cache", err)
			}
		}
		openedMedia, err := librarymedia.Open(ctx, paths.MediaIndex, paths.MediaCache, config.LibraryMedia)
		if err != nil {
			return fail("open FogCast media index", err)
		}
		media = openedMedia
		options = append(options, WithLibraryMedia(media))
	}
	service := newService(config, paths, store, scanner, preparer, client, options...)
	service.coreCatalogPath = config.CoreCatalogPath
	service.LoadFirmware(ctx, config.Firmware.BundledDir, config.Firmware.CatalogDir)
	service.coreLibrarySourceID = config.CoreLibrarySourceID
	service.meshEnsureConfig = config.MeshEnsure
	service.meshPlacementConfig = config.MeshPlacement
	service.SetDisplayPreference(config.MeshPlacement.DisplayPreference)
	service.meshHTTP = &http.Client{}
	if config.ZX81MachineROM.Script != "" {
		service.SetMachineROMLinker(PythonMachineROM{
			Python: config.ZX81MachineROM.Python, Script: config.ZX81MachineROM.Script,
			Image: config.ZX81MachineROM.Image, MistralCV: config.ZX81MachineROM.MistralCV,
		})
	}
	if config.CorePackages.Kit {
		if err := service.openNetworkShares(context.Background()); err != nil {
			return fail("open network shares", err)
		}
		if err := service.openUSBGameDrives(context.Background()); err != nil {
			return fail("open USB games drives", err)
		}
		service.corePackages = kitpackages.NewView(openKitCorePackages, kitpackages.NewFactory(kitpackages.FactoryRoot))
	} else {
		packageRoot := paths.CorePackages
		if packageRoot == "" {
			packageRoot = filepath.Join(filepath.Dir(paths.Index), "core-packages")
		}
		packages, err := corepackage.NewStore(packageRoot)
		if err != nil {
			return fail("open installed core packages", err)
		}
		service.corePackages = packages
	}

	if err := service.retireSupersededLibraries(ctx); err != nil {
		if view, ok := service.corePackages.(*kitpackages.View); ok {
			view.Close()
		}
		return fail("retire superseded mapped libraries", err)
	}
	if err := service.openGamesPlaces(); err != nil {
		if view, ok := service.corePackages.(*kitpackages.View); ok {
			view.Close()
		}
		return fail("open games places", err)
	}
	service.startTargetMonitor()
	return service, nil
}

func newService(config Config, paths Paths, store serviceCatalog, scanner serviceScanner, preparer servicePreparer, client serviceClient, options ...ServiceOption) *Service {
	roots := append([]catalog.Root(nil), config.Libraries...)
	rootsByID := make(map[string]catalog.Root, len(roots))
	for _, root := range roots {
		rootsByID[root.ID] = root
	}
	service := &Service{
		arcade:  arcadeCores{path: arcadeCoresPath(paths)},
		catalog: store, scanner: scanner, preparer: preparer,
		roots: roots, rootsByID: rootsByID,
		targets: append([]TargetConfig(nil), config.Targets...), selectedTarget: config.SelectedTarget,
		targetClients:       make(map[string]serviceClient),
		pairedTargetClients: make(map[string]serviceClient),
		plays:               make(map[string]targetPlay),
		displayMemory:       meshpref.New(),
		requestTimeout:      config.RequestTimeout, uploadTimeout: config.UploadTimeout,
		coreLoadReconcileTimeout: coreLoadReconcileTimeout,
		attractIdle:              config.Library.AttractIdleSeconds,
		preferredRegions:         append([]string(nil), config.Library.PreferredRegions...),
		videoProfile:             defaultVideoProfile(config.Library.VideoProfile),
		librarySources:           append([]LibrarySourceConfig(nil), config.LibrarySources...),
		metadataRoot:             paths.MetadataRoot,
		metadataScope:            config.Metadata.ClientID,
		watchRoot:                strings.TrimSpace(config.Library.WatchRoot),
		folderWatchInterval:      config.FolderWatch.Interval,
		folderWatchOff:           config.FolderWatch.Off,
		kitHost:                  config.CorePackages.Kit,
		pceCDSystemCard:          config.Firmware.PceCDSystemCard,
		megaCDBIOS:               config.Firmware.MegaCDBIOS,
		neoGeoBIOS:               config.Firmware.NeoGeoBIOS,
		n64Boot:                  config.Firmware.N64Boot,
		psxBIOS:                  config.Firmware.PsxBIOS,
		dreamcastBIOS:            config.Firmware.DreamcastBIOS,
		ndsSystemDir:             config.Firmware.NDSSystemDir,
		dreamcastFlash:           config.Firmware.DreamcastFlash,
		misterBootROMs:           config.Firmware.Mister,
		midiEnabled:              config.Midi.Enabled,
		midiSoundFont:            config.Midi.SoundFont,
		net:                      config.Net,
		serial:                   config.Serial,
		catalogAdmission:         make(chan struct{}, 1),
		scanAdmission:            make(chan struct{}, 1),
	}
	if len(service.targets) == 0 {
		enabled := strings.TrimSpace(config.BaseURL) != "" && strings.TrimSpace(config.Token) != ""
		service.targets = []TargetConfig{{Name: "dev", Enabled: enabled, Address: config.BaseURL, Agent: config.Token}}
		service.selectedTarget = "dev"
	}
	if client != nil {
		service.targetClients[service.selectedTarget] = client
		service.pairedTargetClients[service.selectedTarget] = client
	}
	service.pairedTargetConfigs = append([]TargetConfig(nil), service.targets...)
	if scanner, ok := scanner.(*catalog.Scanner); ok {
		scanner.Configured = service.libraryRootsSnapshot
	}
	service.catalogAdmission <- struct{}{}
	service.scanAdmission <- struct{}{}
	scanner.SetAdmissionGate(service.acquireCatalogAdmission)
	for _, option := range options {
		if option != nil {
			option(service)
		}
	}
	service.selectedTargetReconciled = !targetByName(service.targets, service.selectedTarget).Enabled
	service.applyPersistedLibraryOverlay()
	return service
}

func (s *Service) SetDebug(debug func(string)) {
	if scanner, ok := s.scanner.(debugServiceScanner); ok {
		scanner.SetDebug(debug)
	}
}

// StopReading ends the scans and lets go of the network shares, so a share
// that answers slowly or not at all can't hold up the host's stop. Requests
// that read from a share fail.
func (s *Service) StopReading() {
	s.scanMu.Lock()
	s.closing = true
	if s.scanRetryTimer != nil {
		s.scanRetryTimer.Stop()
	}
	cancelScan := s.scanCancel
	s.scanCancel = nil
	s.scanMu.Unlock()
	if cancelScan != nil {
		cancelScan()
	}
	if s.gamesPlaces != nil {
		s.gamesPlaces.halt()
	}
	if s.favoriteCopies != nil {
		s.favoriteCopies.stop()
	}
	if s.networkShares != nil {
		_ = s.networkShares.Close()
	}
	if s.gamesPlaces != nil {
		s.gamesPlaces.wait()
	}
	if s.favoriteCopies != nil {
		<-s.favoriteCopies.done // it uses the catalog, which closes next
	}
}

func (s *Service) Close() error {
	s.closeOnce.Do(func() {
		if view, ok := s.corePackages.(*kitpackages.View); ok {
			view.Close()
		}
		s.StopReading()
		if s.usbGames != nil {
			_ = s.usbGames.Close()
		}
		if s.monitorCancel != nil {
			s.monitorCancel()
		}
		s.cancelTargetLookup()
		if s.monitorDone != nil {
			<-s.monitorDone
		}
		var first error
		if s.closeKitLeases != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			first = s.closeKitLeases(ctx)
			cancel()
		}
		if s.media != nil {
			if err := s.media.Close(); first == nil {
				first = err
			}
		}
		if s.users != nil {
			if err := s.users.Close(); first == nil {
				first = err
			}
		}
		if s.waitForCatalogScan() {
			if err := s.closeCatalog(); first == nil {
				first = err
			}
		} else {
			go func() {
				s.scanWG.Wait()
				_ = s.closeCatalog()
			}()
		}
		s.closeErr = first
	})
	if s.closeErr != nil {
		return canonicalError(protocol.CodeInternal, nil)
	}
	return nil
}

func (s *Service) acquireLifecycle(ctx context.Context) (func(), error) {
	s.lifecycleOnce.Do(func() {
		s.lifecycleAdmission = make(chan struct{}, 1)
		s.lifecycleAdmission <- struct{}{}
	})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.lifecycleAdmission:
		return func() { s.lifecycleAdmission <- struct{}{} }, nil
	}
}
