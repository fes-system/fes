package targetcache

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/fes-system/fes/sources/software/internal/systems"
	"github.com/fes-system/fes/sources/software/protocol"
)

const (
	// This is a requested mode. FAT-backed target paths may synthesize Unix
	// mode bits; Task 15 validates fmask/dmask and Samba/SSH guest access.
	privateDirectoryMode = 0o700
	stalePartPrefix      = ".fogcast-"
	stalePartSuffix      = ".part"
)

type Config struct {
	Root         string
	ActiveRecord string
	MaxBytes     int64
}

type Resolved struct {
	Root string
	Path string
}

type openFileFunc func(string) (*os.File, error)

type SpaceProbe func(string) (int64, error)

type managerOptions struct {
	openFile   openFileFunc
	logger     *slog.Logger
	spaceProbe SpaceProbe
	clock      func() time.Time
}

type Option func(*managerOptions) error

// WithOpenFile replaces the content opener. It exists for deterministic
// verification instrumentation; production callers should use the default.
func WithOpenFile(openFile func(string) (*os.File, error)) Option {
	return func(options *managerOptions) error {
		if openFile == nil {
			return errors.New("target cache file opener cannot be nil")
		}
		options.openFile = openFile
		return nil
	}
}

// WithLogger selects the sink for sanitized cache inventory diagnostics.
func WithLogger(logger *slog.Logger) Option {
	return func(options *managerOptions) error {
		if logger == nil {
			return errors.New("target cache logger cannot be nil")
		}
		options.logger = logger
		return nil
	}
}

// WithSpaceProbe replaces the filesystem free-space probe. It is intended for
// deterministic capacity tests; production callers should use the default.
func WithSpaceProbe(probe SpaceProbe) Option {
	return func(options *managerOptions) error {
		if probe == nil {
			return errors.New("target cache space probe cannot be nil")
		}
		options.spaceProbe = probe
		return nil
	}
}

// WithClock replaces the wall clock used for launch LRU touches.
func WithClock(clock func() time.Time) Option {
	return func(options *managerOptions) error {
		if clock == nil {
			return errors.New("target cache clock cannot be nil")
		}
		options.clock = clock
		return nil
	}
}

type inventoryEntry struct {
	name          string
	path          string
	accountedSize int64
}

type fileStamp struct {
	info os.FileInfo
}

type verificationMemo struct {
	stamp    fileStamp
	verified bool
	size     int64
}

type systemDirectory struct {
	path string
	info os.FileInfo
	root *os.Root
}

type Manager struct {
	config      Config
	root        string
	rootInfo    os.FileInfo
	rootHandle  *os.Root
	extensions  map[protocol.System]map[string]struct{}
	directories map[protocol.System]systemDirectory
	openFile    openFileFunc
	logger      *slog.Logger
	spaceProbe  SpaceProbe
	clock       func() time.Time
	uploadGate  chan struct{}
	activeStore activeStore

	mu            sync.Mutex
	entries       map[inventoryKey]inventoryEntry
	memos         map[inventoryKey]verificationMemo
	usage         int64
	uploading     *inventoryKey
	active        *inventoryKey
	inFlight      map[inventoryKey]uint64
	pendingActive *activeRecord
	recordPresent bool
	launchIntent  *activeRecord
	intentOwner   LaunchIntent
	nextIntentID  uint64
}

func Open(config Config, options ...Option) (*Manager, error) {
	if err := validateConfig(config); err != nil {
		return nil, err
	}
	resolvedRoot, rootInfo, err := prepareRoot(config.Root)
	if err != nil {
		return nil, err
	}

	settings := managerOptions{logger: slog.Default(), spaceProbe: defaultSpaceProbe, clock: time.Now}
	for _, option := range options {
		if option == nil {
			return nil, errors.New("target cache option cannot be nil")
		}
		if err := option(&settings); err != nil {
			return nil, err
		}
	}

	rootHandle, err := os.OpenRoot(resolvedRoot)
	if err != nil {
		return nil, errors.New("open target cache root failed")
	}
	boundRootInfo, err := rootHandle.Stat(".")
	if err != nil || !sameFileInfo(rootInfo, boundRootInfo) {
		_ = rootHandle.Close()
		return nil, errors.New("bind target cache root failed")
	}
	if err := chmodOpenedRoot(rootHandle, privateDirectoryMode); err != nil {
		_ = rootHandle.Close()
		return nil, errors.New("secure target cache root permissions failed")
	}
	boundRootInfo, err = rootHandle.Stat(".")
	currentRootInfo, currentRootErr := os.Lstat(resolvedRoot)
	if err != nil || currentRootErr != nil || !currentRootInfo.IsDir() || !sameFileInfo(boundRootInfo, currentRootInfo) {
		_ = rootHandle.Close()
		return nil, errors.New("recheck target cache root failed")
	}

	manager := &Manager{
		config:      config,
		root:        resolvedRoot,
		rootInfo:    boundRootInfo,
		rootHandle:  rootHandle,
		extensions:  cloneRegisteredExtensions(),
		directories: make(map[protocol.System]systemDirectory),
		openFile:    settings.openFile,
		logger:      settings.logger,
		spaceProbe:  settings.spaceProbe,
		clock:       settings.clock,
		uploadGate:  make(chan struct{}, 1),
		entries:     make(map[inventoryKey]inventoryEntry),
		memos:       make(map[inventoryKey]verificationMemo),
	}
	if len(manager.extensions) == 0 {
		_ = rootHandle.Close()
		return nil, errors.New("target cache registry has no supported systems")
	}
	if err := manager.inventory(); err != nil {
		manager.closeDirectoryHandles()
		return nil, err
	}
	if err := manager.prepareActiveStore(); err != nil {
		manager.closeDirectoryHandles()
		return nil, err
	}
	return manager, nil
}

func validateConfig(config Config) error {
	if config.Root == "" || strings.IndexByte(config.Root, 0) >= 0 || !filepath.IsAbs(config.Root) {
		return errors.New("target cache root must be an absolute path without NUL bytes")
	}
	if config.ActiveRecord != "" && (strings.IndexByte(config.ActiveRecord, 0) >= 0 || !filepath.IsAbs(config.ActiveRecord)) {
		return errors.New("target cache active record must be an absolute path without NUL bytes")
	}
	if config.MaxBytes <= 0 {
		return errors.New("target cache maximum size must be positive")
	}
	return nil
}

func prepareRoot(configured string) (string, os.FileInfo, error) {
	if err := os.MkdirAll(configured, privateDirectoryMode); err != nil {
		return "", nil, errors.New("create target cache root failed")
	}
	resolved, err := filepath.EvalSymlinks(configured)
	if err != nil {
		return "", nil, errors.New("resolve target cache root failed")
	}
	resolved, err = filepath.Abs(resolved)
	if err != nil {
		return "", nil, errors.New("make target cache root absolute failed")
	}
	info, err := os.Lstat(resolved)
	if err != nil || !info.IsDir() {
		return "", nil, errors.New("target cache root is not a directory")
	}
	return filepath.Clean(resolved), info, nil
}

func cloneRegisteredExtensions() map[protocol.System]map[string]struct{} {
	result := make(map[protocol.System]map[string]struct{})
	for _, row := range systems.Rows() {
		if len(row.Extensions) == 0 {
			continue
		}
		allowed := make(map[string]struct{}, len(row.Extensions))
		for _, extension := range row.Extensions {
			allowed[extension] = struct{}{}
		}
		result[row.PlatformID] = allowed
	}
	return result
}

func registeredSystems(extensions map[protocol.System]map[string]struct{}) []protocol.System {
	systems := make([]protocol.System, 0, len(extensions))
	for system := range extensions {
		systems = append(systems, system)
	}
	sort.Slice(systems, func(left, right int) bool {
		return systems[left] < systems[right]
	})
	return systems
}

func (m *Manager) inventory() error {
	rootEntries, err := readDirect(m.rootHandle)
	if err != nil {
		return errors.New("read target cache root failed")
	}
	for _, directoryEntry := range rootEntries {
		name := directoryEntry.Name()
		info, err := m.rootHandle.Lstat(name)
		if err != nil {
			return errors.New("inspect target cache root entry failed")
		}
		system := protocol.System(name)
		if _, registered := m.extensions[system]; registered && info.IsDir() {
			directory, err := m.bindSystemDirectory(system, info)
			if err != nil {
				return err
			}
			m.directories[system] = directory
			continue
		}
		m.usage += knownSize(info)
		if _, registered := m.extensions[system]; registered {
			m.logExcluded(system, "invalid-system-directory", info)
		} else {
			m.logExcluded("", "unfamiliar", info)
		}
	}

	for _, system := range registeredSystems(m.extensions) {
		allowed, registered := m.extensions[system]
		if !registered {
			continue
		}
		if _, exists := m.directories[system]; !exists {
			if err := m.rootHandle.Mkdir(string(system), privateDirectoryMode); err != nil {
				// An invalid direct entry already occupies the registered name.
				if !os.IsExist(err) {
					return errors.New("create target cache system directory failed")
				}
				continue
			}
			info, err := m.rootHandle.Lstat(string(system))
			if err != nil {
				return errors.New("inspect created target cache system directory failed")
			}
			directory, err := m.bindSystemDirectory(system, info)
			if err != nil {
				return err
			}
			m.directories[system] = directory
		}
		directory, ready := m.directories[system]
		if !ready {
			continue
		}
		if err := m.inventorySystem(system, directory, allowed); err != nil {
			return err
		}
	}
	return nil
}

func (m *Manager) bindSystemDirectory(system protocol.System, expected os.FileInfo) (systemDirectory, error) {
	root, err := m.rootHandle.OpenRoot(string(system))
	if err != nil {
		return systemDirectory{}, errors.New("open target cache system directory failed")
	}
	boundInfo, err := root.Stat(".")
	currentInfo, currentErr := m.rootHandle.Lstat(string(system))
	if err != nil || currentErr != nil || !currentInfo.IsDir() || !sameFileInfo(expected, boundInfo) || !sameFileInfo(boundInfo, currentInfo) {
		_ = root.Close()
		return systemDirectory{}, errors.New("bind target cache system directory failed")
	}
	if err := chmodOpenedRoot(root, privateDirectoryMode); err != nil {
		_ = root.Close()
		return systemDirectory{}, errors.New("secure target cache system directory permissions failed")
	}
	boundInfo, err = root.Stat(".")
	currentInfo, currentErr = m.rootHandle.Lstat(string(system))
	if err != nil || currentErr != nil || !currentInfo.IsDir() || !sameFileInfo(boundInfo, currentInfo) {
		_ = root.Close()
		return systemDirectory{}, errors.New("recheck target cache system directory failed")
	}
	return systemDirectory{path: filepath.Join(m.root, string(system)), info: boundInfo, root: root}, nil
}

func (m *Manager) inventorySystem(system protocol.System, directory systemDirectory, allowed map[string]struct{}) error {
	entries, err := readDirect(directory.root)
	if err != nil {
		return errors.New("read target cache system directory failed")
	}
	for _, directoryEntry := range entries {
		name := directoryEntry.Name()
		path := filepath.Join(directory.path, name)
		info, err := directory.root.Lstat(name)
		if err != nil {
			return errors.New("inspect target cache entry failed")
		}
		if info.Mode().IsRegular() && isRecognizedStalePart(name) {
			m.usage += knownSize(info)
			m.logExcluded(system, "stale-part-retained", info)
			continue
		}
		size := knownSize(info)
		m.usage += size
		key, validName := parseInventoryName(name, allowed)
		if !validName {
			m.logExcluded(system, "unfamiliar", info)
			continue
		}
		if !info.Mode().IsRegular() {
			m.logExcluded(system, "invalid-type", info)
			continue
		}
		if info.Size() < 1 || info.Size() > protocol.MaxContentBytes {
			m.logExcluded(system, "invalid-size", info)
			continue
		}
		m.entries[makeInventoryKey(system, key)] = inventoryEntry{name: name, path: path, accountedSize: size}
	}
	return nil
}

func readDirect(root *os.Root) ([]os.DirEntry, error) {
	directory, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	entries, readErr := directory.ReadDir(-1)
	closeErr := directory.Close()
	if readErr != nil {
		return nil, readErr
	}
	if closeErr != nil {
		return nil, closeErr
	}
	sort.Slice(entries, func(left, right int) bool {
		return entries[left].Name() < entries[right].Name()
	})
	return entries, nil
}

func chmodOpenedRoot(root *os.Root, mode os.FileMode) error {
	directory, err := root.Open(".")
	if err != nil {
		return err
	}
	chmodErr := directory.Chmod(mode)
	closeErr := directory.Close()
	if chmodErr != nil {
		return chmodErr
	}
	return closeErr
}

func (m *Manager) closeDirectoryHandles() {
	for _, directory := range m.directories {
		_ = directory.root.Close()
	}
	if m.activeStore.root != nil {
		_ = m.activeStore.root.Close()
	}
	_ = m.rootHandle.Close()
}

func isRecognizedStalePart(name string) bool {
	return strings.HasPrefix(name, stalePartPrefix) && strings.HasSuffix(name, stalePartSuffix)
}

func knownSize(info os.FileInfo) int64 {
	if info == nil || info.Size() <= 0 {
		return 0
	}
	return info.Size()
}

func (m *Manager) logExcluded(system protocol.System, category string, info os.FileInfo) {
	attributes := []slog.Attr{
		slog.String("category", category),
		slog.Int64("size", knownSize(info)),
	}
	if system != "" {
		attributes = append(attributes, slog.String("system", string(system)))
	}
	m.logger.LogAttrs(context.Background(), slog.LevelWarn, "cache entry excluded from verified inventory", attributes...)
}
