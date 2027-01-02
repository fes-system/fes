package fogcast

import (
	"context"
	"github.com/fes-system/fes/sources/software/internal/sharemount"
	"github.com/fes-system/fes/sources/software/internal/usbgames"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/internal/discovery"
	"github.com/fes-system/fes/sources/software/internal/localcores"
	"github.com/fes-system/fes/sources/software/internal/meshcontent"
	"github.com/fes-system/fes/sources/software/internal/meshpref"
	"github.com/fes-system/fes/sources/software/librarymedia"
	"github.com/fes-system/fes/sources/software/libraryuser"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/romsource"
	"github.com/fes-system/fes/sources/software/targetclient"
)

type Progress struct {
	Stage   string `json:"stage"`
	Message string `json:"message"`
}

type ProgressFunc func(Progress)

type serviceCatalog interface {
	Game(context.Context, string) (catalog.Game, error)
	Games(context.Context) ([]catalog.Game, error)
	ShelfCounts(context.Context) (catalog.ShelfCounts, error)
	Search(context.Context, string) ([]catalog.Game, error)
	QueryGames(context.Context, catalog.Query) (catalog.Page, error)
	Platforms(context.Context) ([]catalog.PlatformInfo, error)
	GamesByIDs(context.Context, []string) ([]catalog.Game, error)
	GameMatchesRoot(context.Context, catalog.Game, catalog.Root) (bool, error)
	Close() error
}

type serviceScanner interface {
	Scan(context.Context, []catalog.Root) (catalog.ScanReport, error)
	SetAdmissionGate(func(context.Context) (func(), error))
}

type debugServiceScanner interface {
	SetDebug(func(string))
}

type servicePreparer interface {
	Prepare(context.Context, catalog.Root, catalog.Game) (*romsource.Prepared, error)
	Disks(catalog.Root, catalog.Game) ([]catalog.Game, error)
}

type serviceClient interface {
	ProbeContent(context.Context, protocol.System, protocol.ContentIdentity) (protocol.CacheProbeResponse, error)
	UploadContent(context.Context, protocol.System, protocol.ContentIdentity, io.Reader) (protocol.CacheUploadResponse, error)
	Health(context.Context) (protocol.Health, error)
	Status(context.Context) (protocol.Status, error)
	Stop(context.Context) (protocol.Status, error)
}

type developmentRBFClient interface {
	LoadDevelopmentRBF(context.Context, int64, io.Reader) (protocol.Status, error)
}

type corePackageClient interface {
	LoadCore(context.Context, int64, io.Reader) (protocol.Status, error)
}

type developmentRecoveryClient interface {
	RebootDevelopment(context.Context) (protocol.Status, error)
}

const (
	ExecutionFPGANative      = "fpga_native"
	ExecutionFPGADevelopment = "fpga_development"
	lostLaunchPollInterval   = 25 * time.Millisecond
	coreLoadReconcileTimeout = 2 * time.Second
)

type ServiceOption func(*Service)

func WithUserLibrary(store *libraryuser.Store) ServiceOption {
	return func(service *Service) { service.users = store }
}

func WithLibraryOverlayPath(path string) ServiceOption {
	return func(service *Service) { service.libraryOverlayPath = path }
}

func WithConfigPath(path string) ServiceOption {
	return func(service *Service) { service.configPath = path }
}

func withTargetClientFactory(factory func(TargetConfig) (serviceClient, error)) ServiceOption {
	return func(service *Service) { service.targetClientFactory = factory }
}

func WithLibraryMedia(index *librarymedia.Index) ServiceOption {
	return func(service *Service) { service.media = index }
}

// WithSuggestionRoots configures explicit search roots inspected by
// SuggestLibraryFolders instead of inferring parents from configured libraries.
func WithSuggestionRoots(roots ...string) ServiceOption {
	return func(service *Service) {
		cleaned := make([]string, 0, len(roots))
		for _, root := range roots {
			trimmed := strings.TrimSpace(root)
			if trimmed != "" {
				cleaned = append(cleaned, filepath.Clean(trimmed))
			}
		}
		service.suggestionRoots = cleaned
	}
}

type Service struct {
	arcade            arcadeCores
	targetReset       func(string)
	connectionMu      sync.Mutex
	connection        TargetConnection
	targetConnections map[string]targetConnectionState
	resolveTarget     func(context.Context, string) ([]string, error)
	meshMu            sync.Mutex
	meshNodes         []MeshNode
	// meshNodesRetained is true while meshNodes are the rows kept from an
	// earlier window after a browse error. Guarded by meshMu.
	meshNodesRetained bool
	meshExecute       MeshExecuteSession
	// meshPlacementAsk is the placement request Launch reads. Nil means
	// the launch is not asking, and bind stays on the existing path.
	meshPlacementAsk *MeshPlacementAsk
	// meshPlacementExecutors optionally supplies the executor installed
	// when placement rebinds to that FPGA node and ensure is already on.
	// Production leaves it nil and dials the configured kit.
	meshPlacementExecutors map[string]meshcontent.Executor
	// meshPlacementConfig is [mesh] placement as Open read it.
	// EnableMeshPlacement turns meshPlacement on when it is enabled.
	// With meshPlacement on and no installed ask, Launch and the games
	// list build the ask from the node inventory.
	meshPlacementConfig MeshPlacementConfig
	meshPlacement       bool
	// placementNodes caches the node document reads placement uses for
	// fpga_native eligibility. The key is the node id.
	placementNodes map[string]placementNodeRead
	// libraryNodes caches node-document reads GET /api/v1/library/titles
	// made at the configured [[targets]] address. It is not placement's
	// cache. The key is the node id.
	libraryNodes map[string]placementNodeRead
	// libraryPins is the process-lifetime IP pin for a configured
	// library hostname. The key is the lowercased hostname. It is not
	// persisted; a restart re-pins. Persisting the pin is #396.
	libraryPins map[string]net.IP
	// libraryResolve looks up a configured hostname for that pin. Nil
	// uses the process resolver. Tests inject it.
	libraryResolve   func(context.Context, string) ([]net.IP, error)
	meshEnsureConfig bool
	meshEnsure       bool
	meshHTTP         *http.Client
	meshDialAt       time.Time
	// meshDialID is the selected-target identity of the last dial attempt.
	// meshInstalled is the identity that installed meshExecute. A different
	// selected target drops that executor and dials the new endpoint.
	meshDialID     meshTargetIdentity
	meshInstalled  meshTargetIdentity
	collectNodes   func(context.Context) ([]discovery.ObservedNode, error)
	lookupCancel   context.CancelFunc
	monitorCancel  context.CancelFunc
	monitorDone    chan struct{}
	nextLookup     time.Time
	lookupFailures uint

	// Grants captured by Stop and not yet released. Idle settings may drop
	// the owning client; explicit ReleaseKitLease still frees each one.
	// Invalidating one target removes only that client's grant. A release
	// that fails stays here until a later attempt succeeds. A grant that
	// still backs a remaining play stays here and is not released.
	stoppedKitLeases       []*targetclient.KitLease
	stoppedKitLeaseTargets map[*targetclient.KitLease]string
	lastTargetStop         map[string]time.Time
	// placementHolds counts in-flight launches that share one placement
	// claim. The key is the target client. A failed launch releases the
	// grant only when it is the last in-flight holder and the session did
	// not already hold it. Execution start moves that hold to the session.
	placementHoldMu     sync.Mutex
	placementHolds      map[serviceClient]*placementClaimRecord
	closeKitLeases      func(context.Context) error
	coreCatalogPath     string
	coreLibrarySourceID string
	corePackages        corePackageStore
	catalog             serviceCatalog
	scanner             serviceScanner
	preparer            servicePreparer
	roots               []catalog.Root
	rootsByID           map[string]catalog.Root
	configPath          string
	// storageDir is the catalog's directory; its volume is the one that
	// library storage reports. Empty leaves disk space unknown.
	storageDir          string
	dataExpander        DataPartitionExpander
	configWriteMu       sync.Mutex
	librarySources      []LibrarySourceConfig // guarded by libraryMu
	targets             []TargetConfig
	selectedTarget      string
	targetClients       map[string]serviceClient
	targetClientFactory func(TargetConfig) (serviceClient, error)
	// targetOrigin rebinds input/media to the selected target. The lease is
	// the kit grant already held for that target, and may be nil. Invoke hooks
	// only after dropping targetMu: bridge Dial reads this service under its
	// own locks, so targetMu -> bridge/input locks would invert that order.
	targetOrigin       func(TargetConfig, *targetclient.KitLease)
	targetMu           sync.RWMutex
	settingsTargetHook func() // guarded by targetMu; called after settings release it
	// pairedTargetMu protects the independent paired-target lookup snapshot and
	// lazy client cache. Lock order is targetMu then pairedTargetMu when both
	// are needed; paired reads take only pairedTargetMu and release it before
	// network I/O, so they never wait for a foreground launch's targetMu.
	pairedTargetMu           sync.Mutex
	pairedTargetConfigs      []TargetConfig
	pairedTargetClients      map[string]serviceClient
	requestTimeout           time.Duration
	uploadTimeout            time.Duration
	meshCheckingTimeout      time.Duration
	coreLoadReconcileTimeout time.Duration
	users                    *libraryuser.Store
	media                    *librarymedia.Index
	libraryOverlayPath       string
	librarySettingsOnce      sync.Once
	librarySettingsAdmission chan struct{}
	libraryMu                sync.RWMutex
	// lastScan is the latest successful catalog scan. LocalShelfNotice
	// reads it so an unfiltered games list can explain an empty shelf
	// without dialing a remote target. Guarded by libraryMu.
	lastScan                catalog.ScanReport
	lastScanOK              bool
	attractIdle             int
	preferredRegions        []string
	videoProfile            string
	machineROM              MachineROMLinker
	metadataRoot            string
	metadataScope           string
	watchRoot               string
	folderWatchInterval     time.Duration
	folderWatchOff          bool
	folderWatchFailureMu    sync.Mutex
	folderWatchFailureCount int
	catalogAdmission        chan struct{}
	scanMu                  sync.Mutex
	scanWG                  sync.WaitGroup
	closing                 bool
	scanActive              bool
	scanGeneration          int64
	scanCancel              context.CancelFunc
	scanAdmission           chan struct{}         // held by the one scan under way
	scanRound               libraryScanScope      // what the scan under way reads; guarded by scanMu
	interruptScan           context.CancelFunc    // stops the scan under way for a more urgent one; guarded by scanMu
	scanQueue               libraryScanQueue      // guarded by scanMu
	scanRetries             map[string]*scanRetry // folders to read again, by root id; guarded by scanMu
	scanRetryTimer          *time.Timer           // guarded by scanMu
	scanStatusMu            sync.Mutex
	scanStatus              LibraryScanStatus
	libraryRevision         int64 // moves when the games the library lists change
	suggestionRoots         []string
	catalogCloseWait        time.Duration
	activeExecution         string
	boundKitTarget          string
	activeTarget            string
	activeGameID            string
	activeSystem            protocol.System
	plays                   map[string]targetPlay
	// displayMemory is host process memory for the household display
	// preference and the last play DisplaySink. Open seeds the
	// preference from [mesh] display_preference. The last sink is not
	// written to config.
	displayMemory            *meshpref.Memory
	selectedTargetReconciled bool
	// selectedTargetRepairAllowed permits one same-target connection repair after status is unreachable.
	selectedTargetRepairAllowed bool
	lifecycleOnce               sync.Once
	lifecycleAdmission          chan struct{}
	healthFlightMu              sync.Mutex
	healthFlights               map[string]*healthFlight
	executionMu                 sync.Mutex
	closeOnce                   sync.Once
	catalogCloseOnce            sync.Once
	catalogCloseErr             error
	closeErr                    error

	romCacheMu    sync.Mutex
	romCacheSnaps map[string]romCacheSnapshot

	// bundledFirmware is the imported default firmware, by core and ROM.
	bundledFirmwareMu sync.Mutex
	bundledFirmware   []protocol.BundledFirmware
	discProgress      atomic.Pointer[DiscProgress]
	pceCDSystemCard   string
	megaCDBIOS        string
	neoGeoBIOS        string
	n64Boot           string
	psxBIOS           string
	dreamcastBIOS     string
	ndsSystemDir      string
	dreamcastFlash    string
	misterBootROMs    map[string]string
	// bundledDisks are the imported disks, at most one per core.
	bundledDisks []protocol.BundledDisk
	// bundledSoundFonts are the imported General MIDI SoundFonts, at most one per core.
	bundledSoundFonts []protocol.BundledSoundFont
	// firmwareBundledDir and firmwareCatalogDir are where the objects come
	// from (bundledFirmwareMu); firmwareLoadMu runs one import at a time,
	// firmwareInstallMu one catalog install.
	firmwareBundledDir string
	firmwareCatalogDir string
	// gamesPlaces keeps the library's games folders in step with the places
	// the player gave FES.
	gamesPlaces *gamesPlaces
	// networkShares mounts the remembered network shares on a kit host;
	// nil elsewhere.
	networkShares *sharemount.Manager
	// favoriteCopies keeps the favourites on network shares on the kit's
	// card too; nil where networkShares is.
	favoriteCopies *favoriteCopies
	// usbGames keeps the USB drives chosen for games mounted on a kit
	// host; nil elsewhere.
	usbGames          *usbgames.Manager
	shareBIOSFolders  shareBIOSCache
	firmwareInstallMu sync.Mutex
	firmwareLoadMu    sync.Mutex
	midiMu            sync.Mutex
	midiEnabled       bool
	midiSoundFont     string
	midiCache         midiDigestCache
	netMu             sync.Mutex
	net               protocol.NetSettings
	serialMu          sync.Mutex
	serial            protocol.SerialSettings
	// kitHost is [core_packages] kit: this host drives only the kit's own
	// agent at its loopback address. It never looks the agent up by mDNS
	// and refuses settings edits to its target.
	kitHost bool
	// Serialize local entry preparation through its optional ROM binding.
	kitHostEntryMu   sync.Mutex
	kitHostInventory func(context.Context) ([]localcores.Core, error)
}
