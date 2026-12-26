package corecatalog

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/fes-system/fes/sources/software/coreoptions"
)

// The cores' settings sit beside the index in their own signed file. A kit
// refuses a whole index over one field it does not know, and never asks for a
// file it does not know, so older kits keep reading the index.
const (
	CoreOptionsFile      = "core-options.json"
	CoreOptionsSigFile   = "core-options.json.sig"
	MaxCoreOptionsSize   = 1 << 20
	coreOptionsFormat    = "fes-catalog-core-options"
	coreOptionsVersion   = 1
	coreOptionsSigDomain = "FES-CATALOG-CORE-OPTIONS-V1\n"
)

// CoreOptionsV1 holds the settings of an index's packages.
type CoreOptionsV1 struct {
	Format      string             `json:"format"`
	Version     int                `json:"version"`
	PublisherID string             `json:"publisher_id"`
	Channel     string             `json:"channel"`
	Packages    []PackageOptionsV1 `json:"packages"`
}

// PackageOptionsV1 is bound to one exact package, so a file fetched just before
// or after the index changed cannot give a core another version's settings.
type PackageOptionsV1 struct {
	CoreID    string             `json:"core_id"`
	PackageID string             `json:"package_id"`
	Options   coreoptions.Schema `json:"options"`
}

// SplitCoreOptions moves the settings of idx's cores into their own document.
func SplitCoreOptions(idx *IndexV2) CoreOptionsV1 {
	doc := CoreOptionsV1{Format: coreOptionsFormat, Version: coreOptionsVersion,
		PublisherID: idx.PublisherID, Channel: idx.Channel, Packages: []PackageOptionsV1{}}
	for i := range idx.Cores {
		c := &idx.Cores[i]
		if c.Options != nil {
			doc.Packages = append(doc.Packages, PackageOptionsV1{CoreID: c.CoreID, PackageID: c.Artifact.PackageID, Options: *c.Options})
			c.Options = nil
		}
	}
	return doc
}

// SignCoreOptions signs the exact bytes of an options file with the index key.
func SignCoreOptions(raw []byte, priv ed25519.PrivateKey) (string, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return "", errors.New("catalog v2: invalid ed25519 private key")
	}
	return base64.StdEncoding.EncodeToString(ed25519.Sign(priv, append([]byte(coreOptionsSigDomain), raw...))), nil
}

// ApplyCoreOptions verifies an options file against the index key and gives
// idx's cores the settings of their exact packages. idx is unchanged on error.
func ApplyCoreOptions(idx *IndexV2, raw []byte, sigBase64 string, pub ed25519.PublicKey) error {
	if len(pub) != ed25519.PublicKeySize {
		return errors.New("catalog v2: invalid ed25519 public key")
	}
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(sigBase64))
	if err != nil || !ed25519.Verify(pub, append([]byte(coreOptionsSigDomain), raw...), sig) {
		return fmt.Errorf("%w: core options", ErrSignatureInvalid)
	}
	// Unknown fields are ignored, so this file can grow within version 1.
	var doc CoreOptionsV1
	if err := json.Unmarshal(raw, &doc); err != nil {
		return fmt.Errorf("catalog v2: core options: %w", err)
	}
	if doc.Format != coreOptionsFormat || doc.Version != coreOptionsVersion {
		return errors.New("catalog v2: unsupported core options format")
	}
	if doc.PublisherID != idx.PublisherID || doc.Channel != idx.Channel {
		return fmt.Errorf("catalog v2: core options are for %s/%s, not %s/%s", doc.PublisherID, doc.Channel, idx.PublisherID, idx.Channel)
	}
	cores := append([]CoreV2(nil), idx.Cores...)
	for i := range doc.Packages {
		p := &doc.Packages[i]
		for j := range cores {
			c := &cores[j]
			if c.CoreID != p.CoreID || c.Artifact.PackageID != p.PackageID {
				continue
			}
			c.Options = &p.Options
			if err := validateOptionsV2(*c); err != nil {
				return fmt.Errorf("catalog v2: options for %s: %w", c.CoreID, err)
			}
		}
	}
	idx.Cores = cores
	return nil
}
