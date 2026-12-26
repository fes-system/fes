package corecatalog

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/corepackage"
)

const maxSigBytes = 4096

type Source struct {
	ID          string
	Label       string
	BaseURL     string
	ChannelURLs map[string]string
	Channel     string
	PublicKey   ed25519.PublicKey
	// DelegatedChannels are channels whose index is signed by a channel key
	// that PublicKey certifies (ChannelKeyV1), not by PublicKey itself.
	DelegatedChannels []string
	Official          bool
	Enabled           bool
}

// Delegates reports whether channel's index is signed by a certified channel key.
func (s Source) Delegates(channel string) bool {
	ch := strings.TrimSpace(channel)
	for _, d := range s.DelegatedChannels {
		if d == ch {
			return true
		}
	}
	return false
}

// ResolvedBaseURL returns the channel-specific feed URL when configured via
// ChannelURLs or a {channel} template placeholder, otherwise BaseURL.
func (s Source) ResolvedBaseURL() string {
	ch := strings.TrimSpace(s.Channel)
	if ch != "" && len(s.ChannelURLs) > 0 {
		if u := strings.TrimSpace(s.ChannelURLs[ch]); u != "" {
			return u
		}
	}
	base := strings.TrimSpace(s.BaseURL)
	if ch != "" && strings.Contains(base, "{channel}") {
		return strings.ReplaceAll(base, "{channel}", ch)
	}
	return base
}

type RemoteClient struct {
	HTTPClient     *http.Client
	BlobHTTPClient *http.Client
	CacheDir       string
}

func (c *RemoteClient) httpClient() *http.Client {
	if c != nil && c.HTTPClient != nil {
		return c.HTTPClient
	}
	return http.DefaultClient
}

func (c *RemoteClient) blobHTTPClient() *http.Client {
	if c != nil && c.BlobHTTPClient != nil {
		return c.BlobHTTPClient
	}
	client := c.httpClient()
	if client == http.DefaultClient {
		return client
	}
	// A whole-response timeout suitable for small metadata responses can cut
	// off large artifact bodies. Keep the caller's transport and other client
	// settings, but let the download context control the transfer lifetime.
	clone := *client
	clone.Timeout = 0
	return &clone
}

// FetchIndex downloads and verifies a signed Catalog v2 index from HTTPS or a
// local directory. Signature errors fail immediately without falling back to
// cache. Transport failures fall back to a re-verified cached index when CacheDir
// holds one.
func (c *RemoteClient) FetchIndex(ctx context.Context, src Source) (IndexV2, bool, error) {
	if ctx == nil {
		return IndexV2{}, false, errors.New("catalog v2: missing context")
	}
	if !name.MatchString(src.ID) {
		return IndexV2{}, false, errors.New("catalog v2: invalid source id")
	}
	if len(src.PublicKey) != ed25519.PublicKeySize {
		return IndexV2{}, false, errors.New("catalog v2: invalid source public key")
	}

	delegated := src.Delegates(src.Channel)
	base := src.ResolvedBaseURL()
	raw, sig, fetchErr := c.readRemotePair(ctx, base, "index.json", "index.json.sig", MaxIndexV2Size)
	var cert, certSig []byte
	if fetchErr == nil && delegated {
		cert, certSig, fetchErr = c.readRemotePair(ctx, base, ChannelKeyFile, ChannelKeySigFile, maxChannelKeyBytes)
	}
	if fetchErr == nil {
		key := src.PublicKey
		if delegated {
			ck, err := VerifyChannelKey(cert, string(certSig), src.PublicKey, src.ID, src.Channel)
			if err != nil {
				return IndexV2{}, false, err
			}
			if accepted := c.acceptedChannelKeySerial(src); ck.Serial < accepted {
				return IndexV2{}, false, fmt.Errorf("catalog v2: channel key serial %d is below accepted serial %d", ck.Serial, accepted)
			}
			key = ck.PublicKey()
		}
		idx, verifyErr := VerifyIndexV2(raw, string(sig), key)
		if verifyErr != nil {
			return IndexV2{}, false, verifyErr
		}
		if err := checkIndexChannel(idx, src.Channel); err != nil {
			return IndexV2{}, false, err
		}
		if c != nil && strings.TrimSpace(c.CacheDir) != "" {
			// The verified remote index remains usable even when persistence fails.
			_ = c.writeCachedIndex(src.ID, src.Channel, raw, sig, cert, certSig)
		}
		c.fetchCoreOptions(ctx, src, base, key, &idx)
		return idx, false, nil
	}

	if c != nil && strings.TrimSpace(c.CacheDir) != "" {
		if idx, err := c.cachedIndex(src); err == nil {
			return idx, true, nil
		}
	}
	return IndexV2{}, false, fetchErr
}

// fetchCoreOptions gives idx the settings its cores offer. They only add rows
// to a settings page, so a missing or refused file never holds back the index:
// the cached one is tried, and then the cores show no settings.
func (c *RemoteClient) fetchCoreOptions(ctx context.Context, src Source, base string, key ed25519.PublicKey, idx *IndexV2) {
	raw, sig, err := c.readRemotePair(ctx, base, CoreOptionsFile, CoreOptionsSigFile, MaxCoreOptionsSize)
	if err == nil {
		err = ApplyCoreOptions(idx, raw, string(sig), key)
	}
	if c == nil || strings.TrimSpace(c.CacheDir) == "" {
		return
	}
	dir := c.cachedIndexDir(src.ID, src.Channel)
	if err != nil {
		applyCachedCoreOptions(dir, key, idx)
		return
	}
	if writeFileAtomic(filepath.Join(dir, CoreOptionsFile), raw, 0o644) == nil {
		_ = writeFileAtomic(filepath.Join(dir, CoreOptionsSigFile), sig, 0o644)
	}
}

func applyCachedCoreOptions(dir string, key ed25519.PublicKey, idx *IndexV2) {
	if raw, sig, err := readPair(dir, CoreOptionsFile, CoreOptionsSigFile); err == nil {
		_ = ApplyCoreOptions(idx, raw, string(sig), key)
	}
}

// cachedIndex re-verifies the cached index (and, for a delegated channel, its
// cached channel key) against the source's pinned key.
func (c *RemoteClient) cachedIndex(src Source) (IndexV2, error) {
	dir := c.cachedIndexDir(src.ID, src.Channel)
	raw, sig, err := readPair(dir, "index.json", "index.json.sig")
	if err != nil {
		return IndexV2{}, err
	}
	key := src.PublicKey
	if src.Delegates(src.Channel) {
		ck, err := c.cachedChannelKey(src)
		if err != nil {
			return IndexV2{}, err
		}
		key = ck.PublicKey()
	}
	idx, err := VerifyIndexV2(raw, string(sig), key)
	if err != nil {
		return IndexV2{}, err
	}
	applyCachedCoreOptions(dir, key, &idx)
	return idx, checkIndexChannel(idx, src.Channel)
}

func (c *RemoteClient) cachedChannelKey(src Source) (ChannelKeyV1, error) {
	cert, certSig, err := readPair(c.cachedIndexDir(src.ID, src.Channel), ChannelKeyFile, ChannelKeySigFile)
	if err != nil {
		return ChannelKeyV1{}, err
	}
	return VerifyChannelKey(cert, string(certSig), src.PublicKey, src.ID, src.Channel)
}

// acceptedChannelKeySerial is the serial of the cached, still valid channel
// key, or 0 when there is none. A fetched key must not go below it.
func (c *RemoteClient) acceptedChannelKeySerial(src Source) int64 {
	if c == nil || strings.TrimSpace(c.CacheDir) == "" {
		return 0
	}
	ck, err := c.cachedChannelKey(src)
	if err != nil {
		return 0
	}
	return ck.Serial
}

func checkIndexChannel(idx IndexV2, wantChannel string) error {
	want := strings.TrimSpace(wantChannel)
	if want != "" && idx.Channel != want {
		return fmt.Errorf("catalog v2: signed index channel %q does not match source channel %q", idx.Channel, want)
	}
	return nil
}

func (c *RemoteClient) readRemotePair(ctx context.Context, baseURL, file, sigFile string, limit int64) ([]byte, []byte, error) {
	baseURL = strings.TrimSpace(baseURL)
	if strings.HasPrefix(baseURL, "https://") {
		base := strings.TrimRight(baseURL, "/")
		raw, err := c.httpGetBounded(ctx, base+"/"+file, limit)
		if err != nil {
			return nil, nil, err
		}
		sig, err := c.httpGetBounded(ctx, base+"/"+sigFile, maxSigBytes)
		if err != nil {
			return nil, nil, err
		}
		return raw, sig, nil
	}
	if filepath.IsAbs(baseURL) {
		root, err := os.OpenRoot(baseURL)
		if err != nil {
			return nil, nil, err
		}
		defer root.Close()
		raw, err := readRootBounded(root, file, limit)
		if err != nil {
			return nil, nil, err
		}
		sig, err := readRootBounded(root, sigFile, maxSigBytes)
		if err != nil {
			return nil, nil, err
		}
		return raw, sig, nil
	}
	return nil, nil, errors.New("catalog v2: source base_url must be https:// or an absolute directory")
}

func (c *RemoteClient) httpGetBounded(ctx context.Context, rawURL string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("catalog v2: GET %s returned HTTP %d", rawURL, resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("catalog v2: %s exceeds %d byte limit", rawURL, limit)
	}
	return data, nil
}

func readRootBounded(root *os.Root, rel string, limit int64) ([]byte, error) {
	f, err := root.Open(rel)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("catalog v2: %s exceeds %d byte limit", rel, limit)
	}
	return data, nil
}

func (c *RemoteClient) cachedIndexDir(sourceID, channel string) string {
	ch := strings.TrimSpace(channel)
	if ch == "" {
		return filepath.Join(c.CacheDir, "sources", sourceID)
	}
	return filepath.Join(c.CacheDir, "sources", sourceID, ch)
}

func (c *RemoteClient) writeCachedIndex(sourceID, channel string, raw, sig, cert, certSig []byte) error {
	dir := c.cachedIndexDir(sourceID, channel)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := writeFileAtomic(filepath.Join(dir, "index.json"), raw, 0o644); err != nil {
		return err
	}
	if err := writeFileAtomic(filepath.Join(dir, "index.json.sig"), sig, 0o644); err != nil {
		return err
	}
	if cert == nil {
		return nil
	}
	if err := writeFileAtomic(filepath.Join(dir, ChannelKeyFile), cert, 0o644); err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(dir, ChannelKeySigFile), certSig, 0o644)
}

func readPair(dir, file, sigFile string) ([]byte, []byte, error) {
	raw, err := os.ReadFile(filepath.Join(dir, file))
	if err != nil {
		return nil, nil, err
	}
	sig, err := os.ReadFile(filepath.Join(dir, sigFile))
	if err != nil {
		return nil, nil, err
	}
	return raw, sig, nil
}

// DownloadBlob downloads refURL (resolved against baseURL when relative) into
// destPath, resuming partial HTTPS downloads via Range when a .part file
// exists and verifying exact byte size and SHA-256 before atomic publication.
func (c *RemoteClient) DownloadBlob(ctx context.Context, baseURL, refURL, expectedSHA256 string, expectedSize int64, destPath string, onProgress func(downloaded, total int64)) error {
	if ctx == nil {
		return errors.New("catalog v2: missing download context")
	}
	if !digest.MatchString(expectedSHA256) || expectedSize < 1 {
		return errors.New("catalog v2: invalid expected blob digest or size")
	}
	if strings.TrimSpace(destPath) == "" {
		return errors.New("catalog v2: missing destination path")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if fileMatches(destPath, expectedSHA256, expectedSize) {
		if onProgress != nil {
			onProgress(expectedSize, expectedSize)
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		return err
	}

	resolved, isLocal, localRel, err := resolveBlobTarget(baseURL, refURL)
	if err != nil {
		return err
	}
	partPath := destPath + ".part"
	if isLocal {
		if err := copyLocalBlob(ctx, resolved, localRel, expectedSize, partPath, onProgress); err != nil {
			_ = os.Remove(partPath)
			return err
		}
	} else {
		if err := c.downloadHTTPBlob(ctx, resolved, expectedSize, partPath, onProgress); err != nil {
			return err
		}
	}

	if err := verifyFileDigest(partPath, expectedSHA256, expectedSize); err != nil {
		_ = os.Remove(partPath)
		return err
	}
	return os.Rename(partPath, destPath)
}

func resolveBlobTarget(baseURL, refURL string) (target string, isLocal bool, localRel string, err error) {
	refURL = strings.TrimSpace(refURL)
	if strings.HasPrefix(refURL, "https://") {
		if !validCatalogURL(refURL, false) {
			return "", false, "", errors.New("catalog v2: invalid https blob URL")
		}
		return refURL, false, "", nil
	}
	if !validPath(refURL) {
		return "", false, "", errors.New("catalog v2: invalid blob reference")
	}
	baseURL = strings.TrimSpace(baseURL)
	if strings.HasPrefix(baseURL, "https://") {
		if !validCatalogURL(baseURL, false) {
			return "", false, "", errors.New("catalog v2: invalid https base URL")
		}
		return strings.TrimRight(baseURL, "/") + "/" + refURL, false, "", nil
	}
	if filepath.IsAbs(baseURL) {
		return baseURL, true, refURL, nil
	}
	return "", false, "", errors.New("catalog v2: cannot resolve relative blob URL")
}

func copyLocalBlob(ctx context.Context, baseDir, rel string, expectedSize int64, partPath string, onProgress func(downloaded, total int64)) error {
	root, err := os.OpenRoot(baseDir)
	if err != nil {
		return err
	}
	defer root.Close()
	src, err := root.Open(rel)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.OpenFile(partPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	written, err := copyWithProgress(ctx, dst, io.LimitReader(src, expectedSize+1), 0, expectedSize, onProgress)
	if err == nil {
		err = dst.Sync()
	}
	closeErr := dst.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if written != expectedSize {
		return fmt.Errorf("catalog v2: blob size %d does not match expected %d", written, expectedSize)
	}
	return nil
}

func (c *RemoteClient) downloadHTTPBlob(ctx context.Context, rawURL string, expectedSize int64, partPath string, onProgress func(downloaded, total int64)) error {
	var offset int64
	if info, err := os.Lstat(partPath); err == nil {
		if info.Mode()&os.ModeSymlink == 0 && info.Mode().IsRegular() && info.Size() > 0 && info.Size() < expectedSize {
			offset = info.Size()
		} else {
			_ = os.Remove(partPath)
		}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	if offset > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
	}
	resp, err := c.blobHTTPClient().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	var f *os.File
	switch resp.StatusCode {
	case http.StatusPartialContent:
		if offset == 0 {
			return errors.New("catalog v2: unexpected 206 Partial Content without Range")
		}
		f, err = os.OpenFile(partPath, os.O_WRONLY|os.O_APPEND, 0o600)
	case http.StatusOK:
		offset = 0
		f, err = os.OpenFile(partPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	default:
		return fmt.Errorf("catalog v2: GET %s returned HTTP %d", rawURL, resp.StatusCode)
	}
	if err != nil {
		return err
	}

	remaining := expectedSize - offset
	total, copyErr := copyWithProgress(ctx, f, io.LimitReader(resp.Body, remaining+1), offset, expectedSize, onProgress)
	if copyErr == nil {
		copyErr = f.Sync()
	}
	closeErr := f.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	if total != expectedSize {
		_ = os.Remove(partPath)
		return fmt.Errorf("catalog v2: downloaded size %d does not match expected %d", total, expectedSize)
	}
	return nil
}

func copyWithProgress(ctx context.Context, dst io.Writer, src io.Reader, initial, total int64, onProgress func(downloaded, total int64)) (int64, error) {
	buf := make([]byte, 32<<10)
	written := initial
	if onProgress != nil && initial > 0 {
		onProgress(written, total)
	}
	for {
		if err := ctx.Err(); err != nil {
			return written, err
		}
		n, readErr := src.Read(buf)
		if n > 0 {
			if _, err := dst.Write(buf[:n]); err != nil {
				return written, err
			}
			written += int64(n)
			if written > total {
				return written, fmt.Errorf("catalog v2: blob exceeds expected %d bytes", total)
			}
			if onProgress != nil {
				onProgress(written, total)
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return written, readErr
		}
	}
	return written, nil
}

// FetchAndWrapCore downloads a catalog core entry (either a sealed .fcore or a
// mister-rbf-recipe wrapped locally into a format-2 .fcore), verifies its
// digest and inspection identity, and returns the canonical archive bytes.
func (c *RemoteClient) FetchAndWrapCore(ctx context.Context, src Source, entry CoreV2, tempDir string, onProgress func(stage string, downloaded, total int64)) ([]byte, corepackage.Inspection, error) {
	if strings.TrimSpace(tempDir) == "" {
		return nil, corepackage.Inspection{}, errors.New("catalog v2: missing temp directory")
	}
	switch entry.Artifact.Kind {
	case ArtifactFCore:
		dest := filepath.Join(tempDir, entry.Artifact.PackageID+".fcore")
		err := c.DownloadBlob(ctx, src.ResolvedBaseURL(), entry.Artifact.URL, entry.Artifact.SHA256, entry.Artifact.Size, dest, func(d, tot int64) {
			if onProgress != nil {
				onProgress("downloading", d, tot)
			}
		})
		if err != nil {
			return nil, corepackage.Inspection{}, err
		}
		if onProgress != nil {
			onProgress("verifying", entry.Artifact.Size, entry.Artifact.Size)
		}
		absTempDir, err := filepath.Abs(tempDir)
		if err != nil {
			return nil, corepackage.Inspection{}, err
		}
		archive, err := os.ReadFile(dest)
		if err != nil {
			return nil, corepackage.Inspection{}, err
		}
		staged, err := corepackage.StageBytes(ctx, absTempDir, archive)
		if err != nil {
			return nil, corepackage.Inspection{}, err
		}
		defer staged.Cleanup()
		canonical, err := corepackage.CanonicalArchive(staged.Directory)
		if err != nil {
			return nil, corepackage.Inspection{}, err
		}
		ins := corepackage.Inspection{PackageID: staged.PackageID, Descriptor: staged.Descriptor}
		if err := verifyFCoreDescriptor(ins, entry); err != nil {
			return nil, corepackage.Inspection{}, err
		}
		return canonical, ins, nil

	case ArtifactMiSTerRBFRecipe:
		dest := filepath.Join(tempDir, entry.Artifact.RBFSHA256+".rbf")
		urls := make([]string, 0, 1+len(entry.Artifact.MirrorURLs))
		urls = append(urls, entry.Artifact.UpstreamURL)
		urls = append(urls, entry.Artifact.MirrorURLs...)
		var lastErr error
		for _, u := range urls {
			lastErr = c.DownloadBlob(ctx, src.ResolvedBaseURL(), u, entry.Artifact.RBFSHA256, entry.Artifact.RBFSize, dest, func(d, tot int64) {
				if onProgress != nil {
					onProgress("downloading", d, tot)
				}
			})
			if lastErr == nil {
				break
			}
			if ctx.Err() != nil {
				return nil, corepackage.Inspection{}, ctx.Err()
			}
		}
		if lastErr != nil {
			return nil, corepackage.Inspection{}, lastErr
		}
		if onProgress != nil {
			onProgress("wrapping", entry.Artifact.RBFSize, entry.Artifact.RBFSize)
		}
		rbf, err := os.ReadFile(dest)
		if err != nil {
			return nil, corepackage.Inspection{}, err
		}
		return WrapMiSTerRBF(entry, rbf)

	default:
		return nil, corepackage.Inspection{}, errors.New("catalog v2: unsupported artifact kind")
	}
}

// FetchAndAdmitVideoParts downloads every companion declared in
// entry.Artifact.VideoParts and admits each one against canonicalShell before
// any package or video part is published to the store.
func (c *RemoteClient) FetchAndAdmitVideoParts(ctx context.Context, src Source, entry CoreV2, canonicalShell []byte, tempDir string, onProgress func(stage string, downloaded, total int64)) ([]corepackage.FactoryVideoPart, error) {
	if ctx == nil {
		return nil, errors.New("catalog v2: missing context")
	}
	if entry.Artifact.Kind != ArtifactFCore || len(entry.Artifact.VideoParts) == 0 {
		return nil, nil
	}
	if strings.TrimSpace(tempDir) == "" {
		return nil, errors.New("catalog v2: missing temp directory")
	}
	if err := validateVideoReferences(entry.Artifact.VideoParts); err != nil {
		return nil, err
	}
	parts := make([]corepackage.FactoryVideoPart, 0, len(entry.Artifact.VideoParts))
	for _, ref := range entry.Artifact.VideoParts {
		dest := filepath.Join(tempDir, "video-"+ref.PartID+".tar")
		if err := c.DownloadBlob(ctx, src.ResolvedBaseURL(), ref.ArchivePath, ref.ArchiveSHA256, ref.ArchiveSize, dest, func(d, tot int64) {
			if onProgress != nil {
				onProgress("downloading", d, tot)
			}
		}); err != nil {
			return nil, err
		}
		if onProgress != nil {
			onProgress("verifying", ref.ArchiveSize, ref.ArchiveSize)
		}
		archive, err := os.ReadFile(dest)
		if err != nil {
			return nil, err
		}
		part, err := corepackage.AdmitFactoryVideoPart(ctx, entry.Artifact.PackageID, ref, archive, canonicalShell)
		if err != nil {
			return nil, err
		}
		parts = append(parts, part)
	}
	return parts, nil
}

// VerifyFCoreDescriptor verifies that an inspected .fcore archive matches
// the identity, version, platform, profile, ABI, and required interfaces of
// a catalog core entry.
func VerifyFCoreDescriptor(ins corepackage.Inspection, entry CoreV2) error {
	return verifyFCoreDescriptor(ins, entry)
}

func verifyFCoreDescriptor(ins corepackage.Inspection, entry CoreV2) error {
	d := ins.Descriptor
	if ins.PackageID != entry.Artifact.PackageID || d.Core.ID != entry.CoreID {
		return errors.New("catalog v2: downloaded fcore identity does not match catalog")
	}
	if entry.Version != "" && d.Core.Version != entry.Version {
		return fmt.Errorf("catalog v2: downloaded fcore version %q does not match catalog %q", d.Core.Version, entry.Version)
	}
	if entry.System != "" && d.Core.System != "" && d.Core.System != entry.System {
		return fmt.Errorf("catalog v2: downloaded fcore system %q does not match catalog %q", d.Core.System, entry.System)
	}
	if entry.Compatibility.Platform != "" && d.Target.Platform != entry.Compatibility.Platform {
		return fmt.Errorf("catalog v2: downloaded fcore platform %q does not match catalog %q", d.Target.Platform, entry.Compatibility.Platform)
	}
	if entry.Compatibility.ProgrammingProfile != "" && d.Target.ProgrammingProfile != entry.Compatibility.ProgrammingProfile {
		return fmt.Errorf("catalog v2: downloaded fcore profile %q does not match catalog %q", d.Target.ProgrammingProfile, entry.Compatibility.ProgrammingProfile)
	}
	if entry.Compatibility.ABI.ID != "" {
		if d.ABI.ID != entry.Compatibility.ABI.ID || d.ABI.Major != entry.Compatibility.ABI.Major || d.ABI.Minor != entry.Compatibility.ABI.Minor {
			return fmt.Errorf("catalog v2: downloaded fcore ABI %s %d.%d does not match catalog %s %d.%d",
				d.ABI.ID, d.ABI.Major, d.ABI.Minor,
				entry.Compatibility.ABI.ID, entry.Compatibility.ABI.Major, entry.Compatibility.ABI.Minor)
		}
	}
	if entry.Compatibility.Platform != "" || len(entry.Compatibility.RequiredInterfaces) > 0 {
		reqSet := make(map[InterfaceContract]bool, len(d.Interfaces))
		for _, iface := range d.Interfaces {
			if iface.Required {
				reqSet[InterfaceContract{ID: iface.ID, Major: iface.Major, Minor: iface.Minor}] = true
			}
		}
		wantSet := make(map[InterfaceContract]bool, len(entry.Compatibility.RequiredInterfaces))
		for _, req := range entry.Compatibility.RequiredInterfaces {
			wantSet[req] = true
		}
		if len(reqSet) != len(wantSet) {
			return errors.New("catalog v2: downloaded fcore required interfaces do not match catalog")
		}
		for req := range wantSet {
			if !reqSet[req] {
				return fmt.Errorf("catalog v2: downloaded fcore missing required interface %s %d.%d", req.ID, req.Major, req.Minor)
			}
		}
	}
	return nil
}

// PruneCache evicts the oldest cached files under blobs/ and thumbnails/ inside
// cacheDir until total retained bytes do not exceed maxBytes.
func PruneCache(cacheDir string, maxBytes int64) (int64, error) {
	if maxBytes < 0 {
		return 0, errors.New("catalog v2: negative cache limit")
	}
	type cacheFile struct {
		path    string
		size    int64
		modTime time.Time
	}
	var files []cacheFile
	var total int64
	for _, sub := range []string{"blobs", "thumbnails"} {
		dir := filepath.Join(cacheDir, sub)
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				if errors.Is(walkErr, os.ErrNotExist) {
					return nil
				}
				return walkErr
			}
			if d.IsDir() || d.Type()&os.ModeSymlink != 0 {
				return nil
			}
			info, err := d.Info()
			if err != nil || !info.Mode().IsRegular() {
				return err
			}
			files = append(files, cacheFile{path: path, size: info.Size(), modTime: info.ModTime()})
			total += info.Size()
			return nil
		})
		if err != nil {
			return 0, err
		}
	}
	if total <= maxBytes {
		pruneOrphanedThumbTTLs(cacheDir)
		return 0, nil
	}
	sort.Slice(files, func(i, j int) bool {
		if !files[i].modTime.Equal(files[j].modTime) {
			return files[i].modTime.Before(files[j].modTime)
		}
		return files[i].path < files[j].path
	})
	thumbDirPrefix := filepath.Clean(filepath.Join(cacheDir, "thumbnails")) + string(filepath.Separator)
	ttlDir := filepath.Join(cacheDir, "thumb-ttl")
	var reclaimed int64
	for _, f := range files {
		if total <= maxBytes {
			break
		}
		if err := os.Remove(f.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return reclaimed, err
		}
		if strings.HasPrefix(filepath.Clean(f.path), thumbDirPrefix) {
			_ = os.Remove(filepath.Join(ttlDir, filepath.Base(f.path)+".ttl"))
		}
		total -= f.size
		reclaimed += f.size
	}
	pruneOrphanedThumbTTLs(cacheDir)
	return reclaimed, nil
}

func pruneOrphanedThumbTTLs(cacheDir string) {
	thumbDir := filepath.Join(cacheDir, "thumbnails")
	ttlDir := filepath.Join(cacheDir, "thumb-ttl")
	entries, err := os.ReadDir(ttlDir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() || e.Type()&os.ModeSymlink != 0 {
			continue
		}
		name := e.Name()
		if !strings.HasSuffix(name, ".ttl") {
			continue
		}
		thumbName := strings.TrimSuffix(name, ".ttl")
		if _, err := os.Stat(filepath.Join(thumbDir, thumbName)); errors.Is(err, os.ErrNotExist) {
			_ = os.Remove(filepath.Join(ttlDir, name))
		}
	}
}

func fileMatches(path, expectedSHA256 string, expectedSize int64) bool {
	return verifyFileDigest(path, expectedSHA256, expectedSize) == nil
}

func verifyFileDigest(path, expectedSHA256 string, expectedSize int64) error {
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return errors.New("catalog v2: downloaded file is missing or not regular")
	}
	if info.Size() != expectedSize {
		return fmt.Errorf("catalog v2: file size %d does not match expected %d", info.Size(), expectedSize)
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	if hex.EncodeToString(h.Sum(nil)) != expectedSHA256 {
		return errors.New("catalog v2: file sha256 mismatch")
	}
	return nil
}

func writeFileAtomic(dest string, data []byte, perm os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(dest), ".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmp)
		}
	}()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Chmod(perm); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, dest); err != nil {
		return err
	}
	cleanup = false
	return nil
}
