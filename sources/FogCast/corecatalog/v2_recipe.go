package corecatalog

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/fes-system/fes/sources/software/corepackage"
)

const (
	defaultMiSTerRepository = "https://github.com/MiSTer-devel/Distribution_MiSTer"
	defaultMiSTerRevision   = "0000000000000000000000000000000000000000"
)

// WrapMiSTerRBF verifies raw upstream MiSTer RBF bytes against a catalog
// mister-rbf-recipe entry and wraps them into a canonical format-2 .fcore archive.
func WrapMiSTerRBF(entry CoreV2, rbf []byte) ([]byte, corepackage.Inspection, error) {
	if entry.Artifact.Kind != ArtifactMiSTerRBFRecipe {
		return nil, corepackage.Inspection{}, errors.New("catalog v2: core artifact is not a mister-rbf-recipe")
	}
	if int64(len(rbf)) != entry.Artifact.RBFSize {
		return nil, corepackage.Inspection{}, fmt.Errorf("catalog v2: rbf size %d does not match recipe %d", len(rbf), entry.Artifact.RBFSize)
	}
	sum := sha256.Sum256(rbf)
	rbfDigest := hex.EncodeToString(sum[:])
	if rbfDigest != entry.Artifact.RBFSHA256 {
		return nil, corepackage.Inspection{}, errors.New("catalog v2: rbf sha256 does not match recipe")
	}

	rawEntry, err := json.Marshal(entry)
	if err != nil {
		return nil, corepackage.Inspection{}, err
	}
	canonicalEntry, err := CanonicalizeIndexV2(rawEntry)
	if err != nil {
		return nil, corepackage.Inspection{}, err
	}
	recipeSum := sha256.Sum256(canonicalEntry)

	repo := strings.TrimSpace(entry.Artifact.BuildRepository)
	if repo == "" {
		repo = strings.TrimSpace(entry.Homepage)
	}
	if repo == "" {
		repo = defaultMiSTerRepository
	}
	rev := strings.TrimSpace(entry.Artifact.BuildRevision)
	if rev == "" {
		rev = defaultMiSTerRevision
	}
	toolchain := strings.TrimSpace(entry.Artifact.Toolchain)
	if toolchain == "" {
		toolchain = fmt.Sprintf("upstream published RBF %s", entry.Version)
	}

	ifaces := make([]corepackage.Interface, 0, len(entry.Compatibility.RequiredInterfaces))
	for _, req := range entry.Compatibility.RequiredInterfaces {
		ifaces = append(ifaces, corepackage.Interface{
			ID:       req.ID,
			Major:    req.Major,
			Minor:    req.Minor,
			Required: true,
		})
	}

	desc := corepackage.Descriptor{
		Format: 2,
		Core: corepackage.Core{
			ID:          entry.CoreID,
			Name:        entry.Label,
			Description: entry.Description,
			Version:     entry.Version,
			System:      entry.System,
		},
		Target: corepackage.Target{
			Platform:           entry.Compatibility.Platform,
			Device:             entry.Artifact.TargetDevice,
			ProgrammingProfile: entry.Compatibility.ProgrammingProfile,
		},
		Payload: corepackage.Payload{
			File:   "core.rbf",
			Size:   int64(len(rbf)),
			SHA256: rbfDigest,
		},
		ABI: corepackage.Contract{
			ID:    entry.Compatibility.ABI.ID,
			Major: entry.Compatibility.ABI.Major,
			Minor: entry.Compatibility.ABI.Minor,
		},
		Interfaces: ifaces,
		Build: corepackage.Build{
			ID:           rbfDigest[:32],
			Repository:   repo,
			Revision:     rev,
			RecipeSHA256: hex.EncodeToString(recipeSum[:]),
			Toolchain:    toolchain,
		},
	}
	return corepackage.BuildFormat2Archive(desc, rbf)
}

// MatchLocalRBF finds a matching mister-rbf-recipe entry in idx for the given
// platform and raw .rbf bytes by exact length and SHA-256.
func MatchLocalRBF(idx IndexV2, platform string, rbf []byte) (CoreV2, bool) {
	if len(rbf) == 0 {
		return CoreV2{}, false
	}
	sum := sha256.Sum256(rbf)
	rbfDigest := hex.EncodeToString(sum[:])
	size := int64(len(rbf))
	for _, c := range idx.Cores {
		if c.Compatibility.Platform != platform || c.Artifact.Kind != ArtifactMiSTerRBFRecipe {
			continue
		}
		if c.Artifact.RBFSize == size && c.Artifact.RBFSHA256 == rbfDigest {
			return c, true
		}
	}
	return CoreV2{}, false
}
