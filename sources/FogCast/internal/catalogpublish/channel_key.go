package catalogpublish

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/corecatalog"
)

// ChannelKeyOptions configures IssueChannelKey.
type ChannelKeyOptions struct {
	RootKey   ed25519.PrivateKey
	SourceID  string
	Channel   string
	Serial    int64
	PublicKey ed25519.PublicKey
	IssuedAt  string
	OutputDir string
}

// ChannelKeyResult names the written certificate files.
type ChannelKeyResult struct {
	ChannelKey       corecatalog.ChannelKeyV1 `json:"channel_key"`
	CertPath         string                   `json:"cert_path"`
	SignaturePath    string                   `json:"signature_path"`
	RootPublicKeyHex string                   `json:"root_public_key_hex"`
}

// IssueChannelKey writes channel-key.json and its root signature to OutputDir,
// certifying PublicKey to sign SourceID's Channel index (ADR 0010).
func IssueChannelKey(opts ChannelKeyOptions) (ChannelKeyResult, error) {
	if len(opts.RootKey) != ed25519.PrivateKeySize || len(opts.PublicKey) != ed25519.PublicKeySize {
		return ChannelKeyResult{}, errors.New("catalogpublish: root private key and channel public key are required")
	}
	issued := strings.TrimSpace(opts.IssuedAt)
	if issued == "" {
		issued = time.Now().UTC().Format(time.RFC3339)
	}
	cert := corecatalog.ChannelKeyV1{
		Format:       corecatalog.ChannelKeyFormat,
		Version:      1,
		SourceID:     strings.TrimSpace(opts.SourceID),
		Channel:      strings.TrimSpace(opts.Channel),
		Serial:       opts.Serial,
		PublicKeyHex: hex.EncodeToString(opts.PublicKey),
		IssuedAt:     issued,
	}
	raw, err := json.MarshalIndent(cert, "", "  ")
	if err != nil {
		return ChannelKeyResult{}, err
	}
	raw = append(raw, '\n')
	sig, err := corecatalog.SignChannelKey(raw, opts.RootKey)
	if err != nil {
		return ChannelKeyResult{}, err
	}
	rootPub := opts.RootKey.Public().(ed25519.PublicKey)
	if _, err := corecatalog.VerifyChannelKey(raw, sig, rootPub, cert.SourceID, cert.Channel); err != nil {
		return ChannelKeyResult{}, err
	}
	dir := strings.TrimSpace(opts.OutputDir)
	if dir == "" {
		return ChannelKeyResult{}, errors.New("catalogpublish: output directory is required")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return ChannelKeyResult{}, err
	}
	certPath := filepath.Join(dir, corecatalog.ChannelKeyFile)
	sigPath := filepath.Join(dir, corecatalog.ChannelKeySigFile)
	if err := writeFileAtomic(certPath, raw, 0o644); err != nil {
		return ChannelKeyResult{}, err
	}
	if err := writeFileAtomic(sigPath, []byte(sig+"\n"), 0o644); err != nil {
		return ChannelKeyResult{}, err
	}
	return ChannelKeyResult{
		ChannelKey:       cert,
		CertPath:         certPath,
		SignaturePath:    sigPath,
		RootPublicKeyHex: hex.EncodeToString(rootPub),
	}, nil
}
