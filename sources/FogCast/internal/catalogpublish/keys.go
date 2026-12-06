// Package catalogpublish validates release artifacts, stages content-addressed
// blobs, and publishes or verifies Ed25519-signed Catalog v2 feeds.
package catalogpublish

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const maxKeyBytes = 16 << 10

// KeyInfo summarizes a generated or loaded Ed25519 signing keypair.
type KeyInfo struct {
	PublicKeyHex   string `json:"public_key_hex"`
	PrivateKeyPath string `json:"private_key_path"`
	PublicKeyPath  string `json:"public_key_path,omitempty"`
}

// GenerateKeyPair creates a fresh Ed25519 keypair, writing PKCS#8 PEM to
// privatePath (mode 0600) and optional 64-char hex public key to publicPath.
func GenerateKeyPair(privatePath, publicPath string, force bool) (KeyInfo, error) {
	privPath := strings.TrimSpace(privatePath)
	if privPath == "" {
		return KeyInfo{}, errors.New("catalogpublish: private key path is required")
	}
	pubPath := strings.TrimSpace(publicPath)
	if pubPath != "" {
		same, err := sameKeyTarget(privPath, pubPath)
		if err != nil {
			return KeyInfo{}, err
		}
		if same {
			return KeyInfo{}, errors.New("catalogpublish: private and public key paths must be distinct")
		}
	}
	if !force {
		if err := ensureNotExists(privPath); err != nil {
			return KeyInfo{}, err
		}
		if pubPath != "" {
			if err := ensureNotExists(pubPath); err != nil {
				return KeyInfo{}, err
			}
		}
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return KeyInfo{}, fmt.Errorf("catalogpublish: generate ed25519 key: %w", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return KeyInfo{}, fmt.Errorf("catalogpublish: marshal pkcs8 private key: %w", err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})

	writeKey := writeFileAtomic
	if !force {
		writeKey = writeFileExclusive
	}

	if err := os.MkdirAll(filepath.Dir(privPath), 0o755); err != nil {
		return KeyInfo{}, err
	}
	if err := writeKey(privPath, pemBytes, 0o600); err != nil {
		return KeyInfo{}, err
	}

	pubHex := hex.EncodeToString(pub)
	if pubPath != "" {
		if err := os.MkdirAll(filepath.Dir(pubPath), 0o755); err != nil {
			if !force {
				_ = os.Remove(privPath)
			}
			return KeyInfo{}, err
		}
		if err := writeKey(pubPath, []byte(pubHex+"\n"), 0o644); err != nil {
			if !force {
				_ = os.Remove(privPath)
			}
			return KeyInfo{}, err
		}
	}
	return KeyInfo{
		PublicKeyHex:   pubHex,
		PrivateKeyPath: privPath,
		PublicKeyPath:  pubPath,
	}, nil
}

// LoadPrivateKey loads an Ed25519 private key from PKCS#8 PEM or 64/128-char hex.
func LoadPrivateKey(path string) (ed25519.PrivateKey, error) {
	data, err := readBoundedFile(strings.TrimSpace(path), maxKeyBytes)
	if err != nil {
		return nil, err
	}
	if block, _ := pem.Decode(data); block != nil {
		key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("catalogpublish: parse pkcs8 private key: %w", err)
		}
		edPriv, ok := key.(ed25519.PrivateKey)
		if !ok || len(edPriv) != ed25519.PrivateKeySize {
			return nil, errors.New("catalogpublish: private key is not an ed25519 key")
		}
		return edPriv, nil
	}
	raw, err := hex.DecodeString(strings.TrimSpace(string(data)))
	if err != nil {
		return nil, fmt.Errorf("catalogpublish: parse private key: %w", err)
	}
	switch len(raw) {
	case ed25519.SeedSize:
		return ed25519.NewKeyFromSeed(raw), nil
	case ed25519.PrivateKeySize:
		priv := ed25519.PrivateKey(raw)
		derived := ed25519.NewKeyFromSeed(priv.Seed())
		if !derived.Equal(priv) {
			return nil, errors.New("catalogpublish: ed25519 private key public suffix mismatch")
		}
		return priv, nil
	default:
		return nil, errors.New("catalogpublish: unsupported private key format")
	}
}

// LoadPublicKey loads an Ed25519 public key from a 64-char hex string or a
// file containing 64-char hex or PKIX PEM.
func LoadPublicKey(spec string) (ed25519.PublicKey, error) {
	s := strings.TrimSpace(spec)
	if s == "" {
		return nil, errors.New("catalogpublish: public key is required")
	}
	if len(s) == ed25519.PublicKeySize*2 {
		if raw, err := hex.DecodeString(s); err == nil && len(raw) == ed25519.PublicKeySize {
			return ed25519.PublicKey(raw), nil
		}
	}
	data, err := readBoundedFile(s, maxKeyBytes)
	if err != nil {
		return nil, err
	}
	if block, _ := pem.Decode(data); block != nil {
		key, err := x509.ParsePKIXPublicKey(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("catalogpublish: parse pkix public key: %w", err)
		}
		edPub, ok := key.(ed25519.PublicKey)
		if !ok || len(edPub) != ed25519.PublicKeySize {
			return nil, errors.New("catalogpublish: public key is not an ed25519 key")
		}
		return edPub, nil
	}
	raw, err := hex.DecodeString(strings.TrimSpace(string(data)))
	if err != nil || len(raw) != ed25519.PublicKeySize {
		return nil, errors.New("catalogpublish: unsupported public key format")
	}
	return ed25519.PublicKey(raw), nil
}

func sameKeyTarget(a, b string) (bool, error) {
	infoA, errA := os.Stat(a)
	infoB, errB := os.Stat(b)
	if errA == nil && errB == nil && os.SameFile(infoA, infoB) {
		return true, nil
	}
	resA, err := resolveComparablePath(a)
	if err != nil {
		return false, err
	}
	resB, err := resolveComparablePath(b)
	if err != nil {
		return false, err
	}
	return resA == resB, nil
}

func resolveComparablePath(p string) (string, error) {
	abs, err := filepath.Abs(filepath.Clean(p))
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return resolved, nil
	}
	// Resolve symlinks along the nearest existing ancestor when the leaf does not exist yet.
	dir := abs
	var tail []string
	for {
		parent := filepath.Dir(dir)
		tail = append(tail, filepath.Base(dir))
		if parent == dir {
			break
		}
		if resolved, err := filepath.EvalSymlinks(parent); err == nil {
			parts := make([]string, 0, len(tail)+1)
			parts = append(parts, resolved)
			for i := len(tail) - 1; i >= 0; i-- {
				parts = append(parts, tail[i])
			}
			return filepath.Join(parts...), nil
		}
		dir = parent
	}
	return abs, nil
}

func ensureNotExists(path string) error {
	if _, err := os.Lstat(path); err == nil {
		return fmt.Errorf("catalogpublish: refusing to overwrite existing file %s (pass --force to overwrite)", path)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func readBoundedFile(path string, limit int64) ([]byte, error) {
	if path == "" {
		return nil, errors.New("catalogpublish: missing file path")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("catalogpublish: %s is not a regular file", path)
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("catalogpublish: %s exceeds %d byte limit", path, limit)
	}
	return data, nil
}
