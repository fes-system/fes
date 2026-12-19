// SPDX-License-Identifier: GPL-3.0-or-later

package agentapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"math"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

const (
	// DefaultMeshContentRoot is the shared FESDATA3 directory used by both Linux
	// (/media/fat/fogcast/mesh-content) and bare-metal TamaGo.
	DefaultMeshContentRoot = "fogcast/mesh-content"
	// DefaultMeshLauncherConfigPath is the launcher credential path on FESDATA3.
	DefaultMeshLauncherConfigPath = "fogcast/launcher.json"

	// MeshMaxSlotBatch bounds the number of ids accepted by GET /v1/mesh/content/slots.
	MeshMaxSlotBatch = 128

	// DefaultMeshContentMaxBytes bounds total stored mesh objects.
	DefaultMeshContentMaxBytes int64 = 2 << 30
	// DefaultMeshContentReserveBytes keeps free headroom on FESDATA3.
	DefaultMeshContentReserveBytes int64 = 32 << 20
	// DefaultMeshContentMaxObjectBytes bounds one in-memory pull before commit.
	DefaultMeshContentMaxObjectBytes int64 = 64 << 20

	meshSourceProbeTimeout = 5 * time.Second
	meshPullChunkBytes     = 32 << 10
)

// MeshSlotState matches FogCast internal/meshcontent.SlotState.
type MeshSlotState string

const (
	MeshStatePresent  MeshSlotState = "present"
	MeshStateChecking MeshSlotState = "checking"
	MeshStateMissing  MeshSlotState = "missing"
)

var (
	// ErrMeshContentPullFailed indicates a pull could not verify or commit content.
	ErrMeshContentPullFailed = errors.New("meshcontent: content pull failed")
	errMeshLauncherConfig    = errors.New("mesh content source configuration is invalid")
)

// MeshContentID matches FogCast internal/meshcontent.ContentID ("sha256:<64 hex>").
type MeshContentID struct {
	Algorithm string `json:"algorithm"`
	Digest    string `json:"digest"`
}

func (id MeshContentID) String() string {
	return id.Algorithm + ":" + id.Digest
}

// Validate enforces canonical sha256:<64 lowercase hex>.
func (id MeshContentID) Validate() error {
	if id.Algorithm != "sha256" || len(id.Digest) != 64 {
		return errors.New("content-id is invalid")
	}
	for i := 0; i < len(id.Digest); i++ {
		c := id.Digest[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return errors.New("content-id is invalid")
		}
	}
	return nil
}

// ParseMeshContentID parses canonical "sha256:<64 lowercase hex>".
func ParseMeshContentID(text string) (MeshContentID, error) {
	alg, digest, ok := strings.Cut(text, ":")
	if !ok || strings.Contains(digest, ":") {
		return MeshContentID{}, errors.New("content-id is invalid")
	}
	id := MeshContentID{Algorithm: alg, Digest: digest}
	if err := id.Validate(); err != nil {
		return MeshContentID{}, err
	}
	return id, nil
}

// MeshEligibleABI matches FogCast internal/meshcontent.EligibleABI.
type MeshEligibleABI struct {
	ID    string `json:"id"`
	Major int    `json:"major"`
}

// MeshContentSource supplies bytes for Pull on a bare-metal node.
type MeshContentSource interface {
	Advertises(id MeshContentID) bool
	Open(ctx context.Context, id MeshContentID) (io.ReadCloser, error)
}

type meshLauncherFile struct {
	API      string `json:"api"`
	Token    string `json:"token"`
	TargetID string `json:"target_id"`
}

// LauncherMeshSource reads fogcast/launcher.json via readConfig and queries the
// host's /api/v1/mesh/content/{source,object} endpoints using clientFn.
type LauncherMeshSource struct {
	readConfig func(context.Context) ([]byte, error)
	clientFn   func() (*http.Client, error)
}

// NewLauncherMeshSource constructs a LauncherMeshSource.
func NewLauncherMeshSource(readConfig func(context.Context) ([]byte, error), clientFn func() (*http.Client, error)) *LauncherMeshSource {
	return &LauncherMeshSource{readConfig: readConfig, clientFn: clientFn}
}

func (s *LauncherMeshSource) loadConfig(ctx context.Context) (meshLauncherFile, error) {
	if s == nil || s.readConfig == nil {
		return meshLauncherFile{}, errMeshLauncherConfig
	}
	raw, err := s.readConfig(ctx)
	if err != nil || len(raw) == 0 || len(raw) > 8192 {
		return meshLauncherFile{}, errMeshLauncherConfig
	}
	var cfg meshLauncherFile
	if json.Unmarshal(raw, &cfg) != nil {
		return meshLauncherFile{}, errMeshLauncherConfig
	}
	cfg.API = strings.TrimRight(strings.TrimSpace(cfg.API), "/")
	endpoint, err := url.Parse(cfg.API)
	if err != nil || endpoint.User != nil || endpoint.Host == "" || (endpoint.Scheme != "http" && endpoint.Scheme != "https") {
		return meshLauncherFile{}, errMeshLauncherConfig
	}
	if cfg.Token == "" || strings.TrimSpace(cfg.Token) != cfg.Token || strings.ContainsAny(cfg.Token, "\r\n") {
		return meshLauncherFile{}, errMeshLauncherConfig
	}
	if parsed, err := uuid.Parse(cfg.TargetID); err != nil || parsed.String() != cfg.TargetID {
		return meshLauncherFile{}, errMeshLauncherConfig
	}
	return cfg, nil
}

func (s *LauncherMeshSource) makeRequest(ctx context.Context, cfg meshLauncherFile, endpointPath string, id MeshContentID) (*http.Request, error) {
	u, err := url.Parse(cfg.API + endpointPath)
	if err != nil {
		return nil, err
	}
	q := u.Query()
	q.Set("id", id.String())
	u.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+cfg.Token)
	req.Header.Set("X-FogCast-Target-ID", cfg.TargetID)
	return req, nil
}

// Advertises queries GET <api>/api/v1/mesh/content/source?id=... with a 5 s timeout.
func (s *LauncherMeshSource) Advertises(id MeshContentID) bool {
	if s == nil || s.clientFn == nil || id.Validate() != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), meshSourceProbeTimeout)
	defer cancel()
	cfg, err := s.loadConfig(ctx)
	if err != nil {
		return false
	}
	client, err := s.clientFn()
	if err != nil || client == nil {
		return false
	}
	req, err := s.makeRequest(ctx, cfg, "/api/v1/mesh/content/source", id)
	if err != nil {
		return false
	}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if err != nil || resp.StatusCode != http.StatusOK {
		return false
	}
	var doc struct {
		Advertises bool `json:"advertises"`
	}
	if json.Unmarshal(body, &doc) != nil {
		return false
	}
	return doc.Advertises
}

// Open fetches GET <api>/api/v1/mesh/content/object?id=... as application/octet-stream.
func (s *LauncherMeshSource) Open(ctx context.Context, id MeshContentID) (io.ReadCloser, error) {
	if s == nil || s.clientFn == nil || id.Validate() != nil {
		return nil, errMeshLauncherConfig
	}
	if ctx == nil {
		ctx = context.Background()
	}
	cfg, err := s.loadConfig(ctx)
	if err != nil {
		return nil, err
	}
	client, err := s.clientFn()
	if err != nil || client == nil {
		return nil, errMeshLauncherConfig
	}
	req, err := s.makeRequest(ctx, cfg, "/api/v1/mesh/content/object", id)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errMeshLauncherConfig
	}
	media := strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0])
	if resp.StatusCode != http.StatusOK || !strings.EqualFold(media, "application/octet-stream") {
		_ = resp.Body.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errMeshLauncherConfig
	}
	return resp.Body, nil
}

// MeshContentStoreConfig configures a pure-Go MeshContentStore.
type MeshContentStoreConfig struct {
	FS               ContentFS
	Root             string
	NodeID           string
	Source           MeshContentSource
	MaxBytes         int64
	ReserveBytes     int64
	MaxObjectBytes   int64
	PackageInventory func() ([]MeshEligibleABI, []string)
}

// MeshContentStore implements the bare-metal mesh content store backed by ContentFS.
type MeshContentStore struct {
	fs               ContentFS
	root             string
	nodeID           string
	source           MeshContentSource
	maxBytes         int64
	reserveBytes     int64
	maxObjectBytes   int64
	packageInventory func() ([]MeshEligibleABI, []string)

	mu           sync.Mutex
	inflight     map[string]struct{}
	pendingBytes int64
	commitMu     sync.Mutex
}

// NewMeshContentStore constructs a MeshContentStore.
func NewMeshContentStore(cfg MeshContentStoreConfig) *MeshContentStore {
	root := strings.Trim(path.Clean(strings.TrimSpace(cfg.Root)), "/")
	if root == "" || root == "." {
		root = DefaultMeshContentRoot
	}
	maxBytes := cfg.MaxBytes
	if maxBytes <= 0 {
		maxBytes = DefaultMeshContentMaxBytes
	}
	reserveBytes := cfg.ReserveBytes
	if reserveBytes < 0 {
		reserveBytes = DefaultMeshContentReserveBytes
	}
	maxObj := cfg.MaxObjectBytes
	if maxObj <= 0 {
		maxObj = DefaultMeshContentMaxObjectBytes
	}
	return &MeshContentStore{
		fs:               cfg.FS,
		root:             root,
		nodeID:           strings.TrimSpace(cfg.NodeID),
		source:           cfg.Source,
		maxBytes:         maxBytes,
		reserveBytes:     reserveBytes,
		maxObjectBytes:   maxObj,
		packageInventory: cfg.PackageInventory,
		inflight:         make(map[string]struct{}),
	}
}

// NodeID returns this node's configured identity.
func (s *MeshContentStore) NodeID() string {
	if s == nil {
		return ""
	}
	return s.nodeID
}

// Inventory returns sorted, deduplicated eligible ABIs and package IDs.
func (s *MeshContentStore) Inventory() ([]MeshEligibleABI, []string) {
	if s == nil || s.packageInventory == nil {
		return []MeshEligibleABI{}, nil
	}
	rawABIs, rawPkgs := s.packageInventory()
	seenABI := make(map[MeshEligibleABI]struct{}, len(rawABIs))
	abis := make([]MeshEligibleABI, 0, len(rawABIs))
	for _, abi := range rawABIs {
		if abi.ID == "" || abi.Major < 1 {
			continue
		}
		if _, ok := seenABI[abi]; ok {
			continue
		}
		seenABI[abi] = struct{}{}
		abis = append(abis, abi)
	}
	sort.Slice(abis, func(i, j int) bool {
		if abis[i].ID == abis[j].ID {
			return abis[i].Major < abis[j].Major
		}
		return abis[i].ID < abis[j].ID
	})
	seenPkg := make(map[string]struct{}, len(rawPkgs))
	var pkgs []string
	for _, id := range rawPkgs {
		if len(id) != 64 {
			continue
		}
		if _, ok := seenPkg[id]; ok {
			continue
		}
		seenPkg[id] = struct{}{}
		pkgs = append(pkgs, id)
	}
	sort.Strings(pkgs)
	return abis, pkgs
}

// SourceAdvertises reports whether the configured source advertises id.
func (s *MeshContentStore) SourceAdvertises(id MeshContentID) bool {
	if s == nil || s.source == nil || id.Validate() != nil {
		return false
	}
	return s.source.Advertises(id)
}

func (s *MeshContentStore) objectReady(ctx context.Context, id MeshContentID) bool {
	if s.fs == nil {
		return false
	}
	info, err := s.fs.Stat(ctx, path.Join(s.root, "objects", id.Digest))
	return err == nil && info.Mode().IsRegular()
}

// Slot returns checking (in-flight pull), present (verified on disk), or missing.
func (s *MeshContentStore) Slot(ctx context.Context, id MeshContentID) MeshSlotState {
	if s == nil || id.Validate() != nil {
		return MeshStateMissing
	}
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	_, pulling := s.inflight[id.String()]
	s.mu.Unlock()
	if pulling {
		return MeshStateChecking
	}
	if s.objectReady(ctx, id) {
		return MeshStatePresent
	}
	return MeshStateMissing
}

func (s *MeshContentStore) usedBytes(ctx context.Context) int64 {
	entries, err := s.fs.ReadDir(ctx, path.Join(s.root, "objects"))
	if err != nil {
		return 0
	}
	var used int64
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() || info.Size() < 0 {
			continue
		}
		used += info.Size()
	}
	return used
}

func (s *MeshContentStore) allowedBytes(ctx context.Context, pending int64) int64 {
	if pending < 0 {
		pending = 0
	}
	capBytes := s.maxObjectBytes
	remQuota := s.maxBytes - s.usedBytes(ctx)
	if remQuota > 0 {
		remQuota -= pending
	}
	if remQuota < capBytes {
		capBytes = remQuota
	}
	if _, fsFree, err := s.fs.StatFS(ctx); err == nil {
		var reserve uint64
		if s.reserveBytes > 0 {
			reserve = uint64(s.reserveBytes)
		}
		var avail uint64
		if fsFree > reserve {
			avail = fsFree - reserve
		}
		var remFS int64
		if avail > math.MaxInt64 {
			remFS = math.MaxInt64
		} else {
			remFS = int64(avail)
		}
		remFS -= pending
		if remFS < capBytes {
			capBytes = remFS
		}
	}
	if capBytes < 0 {
		return 0
	}
	return capBytes
}

func (s *MeshContentStore) commitAllowedBytes(ctx context.Context) int64 {
	return s.allowedBytes(ctx, 0)
}

func (s *MeshContentStore) maxAllowedBytes(ctx context.Context) int64 {
	s.mu.Lock()
	pending := s.pendingBytes
	s.mu.Unlock()
	return s.allowedBytes(ctx, pending)
}

// Pull downloads, SHA-256 verifies, and atomically commits id from Source without
// holding the SD lock across network I/O.
func (s *MeshContentStore) Pull(ctx context.Context, id MeshContentID) (MeshSlotState, error) {
	if s == nil || s.fs == nil {
		return "", ErrMeshContentPullFailed
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := id.Validate(); err != nil {
		return "", err
	}
	key := id.String()
	s.mu.Lock()
	if _, pulling := s.inflight[key]; pulling {
		s.mu.Unlock()
		return MeshStateChecking, nil
	}
	if s.objectReady(ctx, id) {
		s.mu.Unlock()
		return MeshStatePresent, nil
	}
	if s.source == nil || !s.source.Advertises(id) {
		s.mu.Unlock()
		return "", ErrMeshContentPullFailed
	}
	s.inflight[key] = struct{}{}
	s.mu.Unlock()
	var myPending int64
	defer func() {
		s.mu.Lock()
		s.pendingBytes -= myPending
		if s.pendingBytes < 0 {
			s.pendingBytes = 0
		}
		delete(s.inflight, key)
		s.mu.Unlock()
	}()

	limit := s.maxAllowedBytes(ctx)
	if limit < 1 {
		return "", ErrMeshContentPullFailed
	}
	body, err := s.source.Open(ctx, id)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", ErrMeshContentPullFailed
	}
	defer body.Close()

	var buf bytes.Buffer
	hasher := sha256.New()
	chunk := make([]byte, meshPullChunkBytes)
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		n, err := body.Read(chunk)
		if n > 0 {
			total += int64(n)
			if total > limit {
				return "", ErrMeshContentPullFailed
			}
			s.mu.Lock()
			s.pendingBytes += int64(n)
			myPending += int64(n)
			s.mu.Unlock()
			_, _ = hasher.Write(chunk[:n])
			_, _ = buf.Write(chunk[:n])
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			return "", ErrMeshContentPullFailed
		}
	}
	if hex.EncodeToString(hasher.Sum(nil)) != id.Digest {
		return "", ErrMeshContentPullFailed
	}
	s.commitMu.Lock()
	defer s.commitMu.Unlock()
	if total > s.commitAllowedBytes(ctx) {
		return "", ErrMeshContentPullFailed
	}
	if err := s.fs.WriteAtomic(ctx, path.Join(s.root, "objects", id.Digest), buf.Bytes()); err != nil {
		return "", ErrMeshContentPullFailed
	}
	return MeshStatePresent, nil
}

// LinkExpansion records name -> id under root/links/<name> after verifying id is present.
func (s *MeshContentStore) LinkExpansion(ctx context.Context, name string, id MeshContentID) error {
	if s == nil || s.fs == nil || !validMeshLinkName(name) || id.Validate() != nil {
		return errors.New("mesh content link is invalid")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if s.Slot(ctx, id) != MeshStatePresent {
		return errors.New("mesh content link: slot is not present")
	}
	body := []byte(id.String() + "\n")
	rel := path.Join(s.root, "links", name)
	if existing, err := s.fs.ReadFile(ctx, rel); err == nil && bytes.Equal(existing, body) {
		return nil
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return s.fs.WriteAtomic(ctx, rel, body)
}

func validMeshLinkName(name string) bool {
	if name == "" || len(name) > 64 || name[0] < 'a' || name[0] > 'z' {
		return false
	}
	for i := 1; i < len(name); i++ {
		c := name[i]
		switch {
		case (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '-' || c == '.':
		default:
			return false
		}
	}
	return true
}
