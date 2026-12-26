package catalogpublish

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/corecatalog"
)

const (
	maxIconBytes    = 4 << 20
	maxPreviewBytes = 8 << 20
	maxThemeBytes   = 1 << 20
	maxRoomZipBytes = 128 << 20
	maxSoftwareSize = 512 << 20
	maxOSImageSize  = 4 << 30
	maxSigBytes     = 4096
)

// PublishOptions configures Catalog v2 validation, blob staging, and signing.
type PublishOptions struct {
	SpecPath      string
	BaseDir       string
	OutputDir     string
	PrivateKey    ed25519.PrivateKey
	PublishedAt   string
	BlobURLPrefix string
}

// PublishResult summarizes a published Catalog v2 feed.
type PublishResult struct {
	Index           corecatalog.IndexV2 `json:"index"`
	IndexPath       string              `json:"index_path"`
	SignaturePath   string              `json:"signature_path"`
	IndexSHA256     string              `json:"index_sha256"`
	SignatureBase64 string              `json:"signature_base64"`
	PublicKeyHex    string              `json:"public_key_hex"`
	BlobsWritten    int                 `json:"blobs_written"`
	BlobsReused     int                 `json:"blobs_reused"`
}

// VerifyOptions configures offline verification of a published Catalog v2 directory.
type VerifyOptions struct {
	Dir       string
	PublicKey ed25519.PublicKey
	// Delegated means PublicKey is the root key: the index is signed by the
	// channel key that Dir's channel-key.json certifies under PublicKey.
	Delegated  bool
	Channel    string
	CheckBlobs bool
}

// VerifyResult summarizes a verified Catalog v2 directory.
type VerifyResult struct {
	Index        corecatalog.IndexV2 `json:"index"`
	IndexSHA256  string              `json:"index_sha256"`
	PublicKeyHex string              `json:"public_key_hex"`
	// ChannelKey is the certified signing key of a delegated channel.
	ChannelKey   *corecatalog.ChannelKeyV1 `json:"channel_key,omitempty"`
	BlobsChecked int                       `json:"blobs_checked"`
}

// feedFile is a signed document or signature at the root of a feed.
type feedFile struct {
	name string
	data []byte
}

type stagedBlob struct {
	relPath string
	sha256  string
	size    int64
	data    []byte
	srcPath string
}

type publisher struct {
	ctx           context.Context
	baseDir       string
	blobURLPrefix string
	tempDir       string
	blobs         map[string]stagedBlob
}

// Publish validates a declarative Spec and its referenced artifacts, writes
// content-addressed blobs first, and atomically publishes canonical index.json
// and core-options.json with their Ed25519 signatures.
func Publish(ctx context.Context, opts PublishOptions) (PublishResult, error) {
	if ctx == nil {
		return PublishResult{}, errors.New("catalogpublish: context is required")
	}
	if err := ctx.Err(); err != nil {
		return PublishResult{}, err
	}
	if len(opts.PrivateKey) != ed25519.PrivateKeySize {
		return PublishResult{}, errors.New("catalogpublish: invalid ed25519 private key")
	}
	outDir := filepath.Clean(strings.TrimSpace(opts.OutputDir))
	if outDir == "" || outDir == "." || outDir == string(filepath.Separator) {
		return PublishResult{}, errors.New("catalogpublish: output directory must be a named path")
	}
	prefix, err := normalizeBlobURLPrefix(opts.BlobURLPrefix)
	if err != nil {
		return PublishResult{}, err
	}
	spec, err := LoadSpec(opts.SpecPath)
	if err != nil {
		return PublishResult{}, err
	}

	baseDir := strings.TrimSpace(opts.BaseDir)
	if baseDir == "" {
		baseDir = filepath.Dir(opts.SpecPath)
	}
	absBaseDir, err := filepath.Abs(baseDir)
	if err != nil {
		return PublishResult{}, err
	}

	publishedAt := strings.TrimSpace(opts.PublishedAt)
	if publishedAt == "" {
		publishedAt = strings.TrimSpace(spec.PublishedAt)
	}
	if publishedAt == "" {
		publishedAt = time.Now().UTC().Format(time.RFC3339)
	}
	if _, err := time.Parse(time.RFC3339, publishedAt); err != nil {
		return PublishResult{}, fmt.Errorf("catalogpublish: invalid published_at %q: %w", publishedAt, err)
	}

	tempDir, err := os.MkdirTemp("", "fes-catalog-publish-")
	if err != nil {
		return PublishResult{}, err
	}
	defer os.RemoveAll(tempDir)
	if resolved, evalErr := filepath.EvalSymlinks(tempDir); evalErr == nil {
		tempDir = resolved
	}

	p := &publisher{
		ctx:           ctx,
		baseDir:       absBaseDir,
		blobURLPrefix: prefix,
		tempDir:       tempDir,
		blobs:         make(map[string]stagedBlob),
	}

	idx, err := p.buildIndex(spec, publishedAt)
	if err != nil {
		return PublishResult{}, err
	}

	options := corecatalog.SplitCoreOptions(&idx)
	raw, err := json.Marshal(idx)
	if err != nil {
		return PublishResult{}, err
	}
	if _, err := corecatalog.DecodeIndexV2(raw); err != nil {
		return PublishResult{}, fmt.Errorf("catalogpublish: validate index: %w", err)
	}
	canonical, err := corecatalog.CanonicalizeIndexV2(raw)
	if err != nil {
		return PublishResult{}, fmt.Errorf("catalogpublish: canonicalize index: %w", err)
	}

	sig, err := corecatalog.SignIndexV2(canonical, opts.PrivateKey)
	if err != nil {
		return PublishResult{}, err
	}
	pub := opts.PrivateKey.Public().(ed25519.PublicKey)
	verifiedIdx, err := corecatalog.VerifyIndexV2(canonical, sig, pub)
	if err != nil {
		return PublishResult{}, fmt.Errorf("catalogpublish: verify signed index: %w", err)
	}
	optionsRaw, err := json.Marshal(options)
	if err != nil {
		return PublishResult{}, err
	}
	if len(optionsRaw) > corecatalog.MaxCoreOptionsSize {
		return PublishResult{}, errors.New("catalogpublish: core options exceed the size limit")
	}
	optionsSig, err := corecatalog.SignCoreOptions(optionsRaw, opts.PrivateKey)
	if err != nil {
		return PublishResult{}, err
	}
	if err := corecatalog.ApplyCoreOptions(&verifiedIdx, optionsRaw, optionsSig, pub); err != nil {
		return PublishResult{}, fmt.Errorf("catalogpublish: verify core options: %w", err)
	}

	indexSum := sha256.Sum256(canonical)
	indexSHA := hex.EncodeToString(indexSum[:])
	written, reused, err := p.publishGeneration(outDir, indexSHA, []feedFile{
		{"index.json", canonical},
		{"index.json.sig", []byte(sig + "\n")},
		{corecatalog.CoreOptionsFile, optionsRaw},
		{corecatalog.CoreOptionsSigFile, []byte(optionsSig + "\n")},
	})
	if err != nil {
		return PublishResult{}, err
	}

	indexPath := filepath.Join(outDir, "index.json")
	sigPath := filepath.Join(outDir, "index.json.sig")
	return PublishResult{
		Index:           verifiedIdx,
		IndexPath:       indexPath,
		SignaturePath:   sigPath,
		IndexSHA256:     indexSHA,
		SignatureBase64: sig,
		PublicKeyHex:    hex.EncodeToString(pub),
		BlobsWritten:    written,
		BlobsReused:     reused,
	}, nil
}
