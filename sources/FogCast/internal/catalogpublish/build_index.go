package catalogpublish

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/fes-system/fes/sources/fpga/expansion"
	"github.com/fes-system/fes/sources/software/appliance/software"
	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/coreoptions"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/internal/bundledfirmware"
	"github.com/fes-system/fes/sources/software/internal/startergame"
	"github.com/fes-system/fes/sources/software/ui/rooms"
	"github.com/fes-system/fes/sources/software/ui/theme"
)

func (p *publisher) buildIndex(spec Spec, publishedAt string) (corecatalog.IndexV2, error) {
	idx := corecatalog.IndexV2{
		SchemaVersion: corecatalog.SchemaVersionV2,
		PublisherID:   strings.TrimSpace(spec.PublisherID),
		Channel:       strings.TrimSpace(spec.Channel),
		PublishedAt:   publishedAt,
		Cores:         make([]corecatalog.CoreV2, 0, len(spec.Cores)),
		Rooms:         make([]corecatalog.RoomV2, 0, len(spec.Rooms)),
		Themes:        make([]corecatalog.ThemeV2, 0, len(spec.Themes)),
		KitSoftware:   make([]corecatalog.SoftwareV2, 0, len(spec.KitSoftware)),
		OSImages:      make([]corecatalog.OSImageV2, 0, len(spec.OSImages)),
	}

	for i, c := range spec.Cores {
		entry, err := p.buildCore(c)
		if err != nil {
			return corecatalog.IndexV2{}, fmt.Errorf("catalogpublish: cores[%d]: %w", i, err)
		}
		idx.Cores = append(idx.Cores, entry)
	}
	sort.Slice(idx.Cores, func(i, j int) bool {
		if idx.Cores[i].CoreID != idx.Cores[j].CoreID {
			return idx.Cores[i].CoreID < idx.Cores[j].CoreID
		}
		return idx.Cores[i].Compatibility.Platform < idx.Cores[j].Compatibility.Platform
	})

	for i, r := range spec.Rooms {
		entry, err := p.buildRoom(r)
		if err != nil {
			return corecatalog.IndexV2{}, fmt.Errorf("catalogpublish: rooms[%d]: %w", i, err)
		}
		idx.Rooms = append(idx.Rooms, entry)
	}
	sort.Slice(idx.Rooms, func(i, j int) bool { return idx.Rooms[i].ID < idx.Rooms[j].ID })

	for i, th := range spec.Themes {
		entry, err := p.buildTheme(th)
		if err != nil {
			return corecatalog.IndexV2{}, fmt.Errorf("catalogpublish: themes[%d]: %w", i, err)
		}
		idx.Themes = append(idx.Themes, entry)
	}
	sort.Slice(idx.Themes, func(i, j int) bool { return idx.Themes[i].ID < idx.Themes[j].ID })

	for i, sw := range spec.KitSoftware {
		entry, err := p.buildSoftware(sw, publishedAt)
		if err != nil {
			return corecatalog.IndexV2{}, fmt.Errorf("catalogpublish: kit_software[%d]: %w", i, err)
		}
		idx.KitSoftware = append(idx.KitSoftware, entry)
	}
	sort.Slice(idx.KitSoftware, func(i, j int) bool {
		if idx.KitSoftware[i].Platform != idx.KitSoftware[j].Platform {
			return idx.KitSoftware[i].Platform < idx.KitSoftware[j].Platform
		}
		return idx.KitSoftware[i].ID < idx.KitSoftware[j].ID
	})

	for i, img := range spec.OSImages {
		entry, err := p.buildOSImage(img, publishedAt)
		if err != nil {
			return corecatalog.IndexV2{}, fmt.Errorf("catalogpublish: os_images[%d]: %w", i, err)
		}
		idx.OSImages = append(idx.OSImages, entry)
	}
	sort.Slice(idx.OSImages, func(i, j int) bool {
		if idx.OSImages[i].Platform != idx.OSImages[j].Platform {
			return idx.OSImages[i].Platform < idx.OSImages[j].Platform
		}
		return idx.OSImages[i].ID < idx.OSImages[j].ID
	})

	for i, f := range spec.Firmware {
		entry, err := p.buildFirmware(f)
		if err != nil {
			return corecatalog.IndexV2{}, fmt.Errorf("catalogpublish: firmware[%d]: %w", i, err)
		}
		idx.Firmware = append(idx.Firmware, entry)
	}
	sort.Slice(idx.Firmware, func(i, j int) bool { return idx.Firmware[i].ID < idx.Firmware[j].ID })

	for i, g := range spec.StarterGames {
		entry, err := p.buildStarterGame(g)
		if err != nil {
			return corecatalog.IndexV2{}, fmt.Errorf("catalogpublish: starter_games[%d]: %w", i, err)
		}
		idx.StarterGames = append(idx.StarterGames, entry)
	}
	sort.Slice(idx.StarterGames, func(i, j int) bool { return idx.StarterGames[i].ID < idx.StarterGames[j].ID })

	return idx, nil
}

// buildStarterGame lists one staged starter game object as an archive blob.
func (p *publisher) buildStarterGame(g StarterGameSpec) (corecatalog.StarterGameV2, error) {
	if strings.TrimSpace(g.Dir) == "" {
		return corecatalog.StarterGameV2{}, errors.New("dir is required")
	}
	game, err := startergame.LoadDir(p.resolvePath(g.Dir))
	if err != nil {
		return corecatalog.StarterGameV2{}, err
	}
	data, err := startergame.Archive(game)
	if err != nil {
		return corecatalog.StarterGameV2{}, err
	}
	blob := p.stageBytesBlob(data, ".tar")
	return startergame.Entry(game, p.blobURL(blob.relPath), blob.sha256, blob.size), nil
}

// buildFirmware lists one staged bundled-firmware object as an archive blob.
func (p *publisher) buildFirmware(f FirmwareSpec) (corecatalog.FirmwareV2, error) {
	if strings.TrimSpace(f.Dir) == "" {
		return corecatalog.FirmwareV2{}, errors.New("dir is required")
	}
	fw, err := bundledfirmware.LoadDir(p.resolvePath(f.Dir))
	if err != nil {
		return corecatalog.FirmwareV2{}, err
	}
	data, err := bundledfirmware.Archive(fw)
	if err != nil {
		return corecatalog.FirmwareV2{}, err
	}
	blob := p.stageBytesBlob(data, ".tar")
	return bundledfirmware.Entry(fw, p.blobURL(blob.relPath), blob.sha256, blob.size), nil
}

func (p *publisher) buildCore(c CoreSpec) (corecatalog.CoreV2, error) {
	kind := strings.TrimSpace(c.Kind)
	if kind == "" {
		switch {
		case strings.TrimSpace(c.Archive) != "":
			kind = string(corecatalog.ArtifactFCore)
		case strings.TrimSpace(c.UpstreamURL) != "":
			kind = string(corecatalog.ArtifactMiSTerRBFRecipe)
		default:
			return corecatalog.CoreV2{}, errors.New("missing artifact kind (set kind, archive, or upstream_url)")
		}
	}

	var iconRef *corecatalog.BlobRef
	if strings.TrimSpace(c.Icon) != "" {
		ref, err := p.stageSmallFileBlob(c.Icon, maxIconBytes, "")
		if err != nil {
			return corecatalog.CoreV2{}, fmt.Errorf("icon: %w", err)
		}
		iconRef = &ref
	}

	media := normalizeMediaProfile(c.MediaProfile)

	switch corecatalog.ArtifactKind(kind) {
	case corecatalog.ArtifactFCore:
		return p.buildFCore(c, iconRef, media)
	case corecatalog.ArtifactMiSTerRBFRecipe:
		if c.OptionsFile != "" {
			return corecatalog.CoreV2{}, errors.New("options_file requires an fcore")
		}
		return p.buildMiSTerRecipeCore(c, iconRef, media)
	default:
		return corecatalog.CoreV2{}, fmt.Errorf("unsupported core artifact kind %q", kind)
	}
}

// The publisher signs the declaration itself. No local paths enter the
// index. DecodeIndexV2 checks the result against the archive's interfaces.
func (p *publisher) readOptions(name string) (*coreoptions.Schema, error) {
	if name == "" {
		return nil, nil
	}
	data, err := readRegularBounded(p.resolvePath(name), corecatalog.MaxCoreRecordsBytes)
	if err != nil {
		return nil, err
	}
	if !utf8.Valid(data) {
		return nil, errors.New("invalid UTF-8")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var schema coreoptions.Schema
	if err := dec.Decode(&schema); err != nil {
		return nil, err
	}
	var extra any
	if dec.Decode(&extra) != io.EOF {
		return nil, errors.New("trailing options data")
	}
	return &schema, nil
}

func (p *publisher) buildFCore(c CoreSpec, iconRef *corecatalog.BlobRef, media corecatalog.MediaProfileV2) (corecatalog.CoreV2, error) {
	archivePath := p.resolvePath(c.Archive)
	data, err := readRegularBounded(archivePath, corepackage.MaxArchiveSize)
	if err != nil {
		return corecatalog.CoreV2{}, fmt.Errorf("archive: %w", err)
	}
	staged, err := corepackage.StageBytes(p.ctx, p.tempDir, data)
	if err != nil {
		return corecatalog.CoreV2{}, fmt.Errorf("stage fcore: %w", err)
	}
	defer staged.Cleanup()

	canonicalShell, err := corepackage.CanonicalArchive(staged.Directory)
	if err != nil {
		return corecatalog.CoreV2{}, fmt.Errorf("canonical fcore: %w", err)
	}
	d := staged.Descriptor
	if err := checkC64Media(d, media, c.Presentation); err != nil {
		return corecatalog.CoreV2{}, err
	}

	coreID, err := matchOrDefault("core_id", c.CoreID, d.Core.ID)
	if err != nil {
		return corecatalog.CoreV2{}, err
	}
	version, err := matchOrDefault("version", c.Version, d.Core.Version)
	if err != nil {
		return corecatalog.CoreV2{}, err
	}
	system, err := matchOrDefault("system", c.System, d.Core.System)
	if err != nil {
		return corecatalog.CoreV2{}, err
	}
	if strings.TrimSpace(system) == "" {
		return corecatalog.CoreV2{}, errors.New("system must be declared in spec or fcore descriptor for catalog v2")
	}
	platform, err := matchOrDefault("compatibility.platform", c.Compatibility.Platform, d.Target.Platform)
	if err != nil {
		return corecatalog.CoreV2{}, err
	}
	profile, err := matchOrDefault("compatibility.programming_profile", c.Compatibility.ProgrammingProfile, d.Target.ProgrammingProfile)
	if err != nil {
		return corecatalog.CoreV2{}, err
	}
	if c.Compatibility.ABI != nil {
		if c.Compatibility.ABI.ID != d.ABI.ID || c.Compatibility.ABI.Major != d.ABI.Major || c.Compatibility.ABI.Minor != d.ABI.Minor {
			return corecatalog.CoreV2{}, fmt.Errorf("compatibility.abi %s %d.%d does not match fcore descriptor %s %d.%d",
				c.Compatibility.ABI.ID, c.Compatibility.ABI.Major, c.Compatibility.ABI.Minor,
				d.ABI.ID, d.ABI.Major, d.ABI.Minor)
		}
	}

	reqIfaces := extractRequiredInterfaces(d.Interfaces)
	if len(c.Compatibility.RequiredInterfaces) > 0 {
		if err := verifyContractSet(c.Compatibility.RequiredInterfaces, reqIfaces); err != nil {
			return corecatalog.CoreV2{}, err
		}
	}

	options, err := p.readOptions(c.OptionsFile)
	if err != nil {
		return corecatalog.CoreV2{}, fmt.Errorf("options_file: %w", err)
	}

	videoRefs := make([]corepackage.FactoryVideoReference, 0, len(c.VideoParts))
	for _, vp := range c.VideoParts {
		if vp.Profile != "direct" && vp.Profile != "scanlines" {
			return corecatalog.CoreV2{}, fmt.Errorf("video_parts profile %q must be direct or scanlines", vp.Profile)
		}
		partPath := p.resolvePath(vp.Archive)
		partBytes, err := readRegularBounded(partPath, corepackage.MaxFactoryVideoArchiveSize)
		if err != nil {
			return corecatalog.CoreV2{}, fmt.Errorf("video_parts[%s]: %w", vp.Profile, err)
		}
		asset, err := expansion.ReadAsset(bytes.NewReader(partBytes))
		if err != nil {
			return corecatalog.CoreV2{}, fmt.Errorf("video_parts[%s]: read asset: %w", vp.Profile, err)
		}
		blob := p.stageBytesBlob(partBytes, ".tar")
		// FactoryVideoReference.ArchivePath must remain relative even when BlobURLPrefix is set.
		ref := corepackage.FactoryVideoReference{
			ArchivePath:   blob.relPath,
			ArchiveSHA256: blob.sha256,
			ArchiveSize:   blob.size,
			PartID:        asset.ID,
			Profile:       vp.Profile,
		}
		if _, err := corepackage.AdmitFactoryVideoPart(p.ctx, staged.PackageID, ref, partBytes, canonicalShell); err != nil {
			return corecatalog.CoreV2{}, fmt.Errorf("video_parts[%s]: admit: %w", vp.Profile, err)
		}
		videoRefs = append(videoRefs, ref)
	}
	sort.Slice(videoRefs, func(i, j int) bool { return videoRefs[i].Profile < videoRefs[j].Profile })

	archiveBlob := p.stageBytesBlob(data, ".fcore")
	origin := corecatalog.CoreOrigin(strings.TrimSpace(c.Origin))
	if origin == "" {
		origin = corecatalog.OriginFESNative
	}
	familyID := strings.TrimSpace(c.FamilyID)
	if familyID == "" {
		familyID = system
	}
	label := strings.TrimSpace(c.Label)
	if label == "" {
		label = d.Core.Name
	}
	desc := strings.TrimSpace(c.Description)
	if desc == "" {
		desc = d.Core.Description
	}

	return corecatalog.CoreV2{
		CoreID:       coreID,
		System:       system,
		FamilyID:     familyID,
		Label:        label,
		Description:  desc,
		CoreClass:    corecatalog.CoreClass(strings.TrimSpace(c.CoreClass)),
		SystemGroup:  strings.TrimSpace(c.SystemGroup),
		Origin:       origin,
		Standing:     corecatalog.CoreStanding(strings.TrimSpace(c.Standing)),
		ReleaseScope: corecatalog.ReleaseScope(strings.TrimSpace(c.ReleaseScope)),
		Presentation: c.Presentation,
		Options:      options,
		Source:       c.Source,
		Credits:      c.Credits,
		Version:      version,
		License:      strings.TrimSpace(c.License),
		Homepage:     strings.TrimSpace(c.Homepage),
		ReleaseNotes: c.ReleaseNotes,
		Icon:         iconRef,
		Compatibility: corecatalog.CompatibilityV2{
			Platform:           platform,
			ProgrammingProfile: profile,
			ABI: corecatalog.ABIContract{
				ID:    d.ABI.ID,
				Major: d.ABI.Major,
				Minor: d.ABI.Minor,
			},
			RequiredInterfaces: reqIfaces,
		},
		MediaProfile: media,
		Artifact: corecatalog.ArtifactV2{
			Kind:       corecatalog.ArtifactFCore,
			URL:        p.blobURL(archiveBlob.relPath),
			SHA256:     archiveBlob.sha256,
			Size:       archiveBlob.size,
			PackageID:  staged.PackageID,
			VideoParts: videoRefs,
		},
	}, nil
}

func (p *publisher) buildMiSTerRecipeCore(c CoreSpec, iconRef *corecatalog.BlobRef, media corecatalog.MediaProfileV2) (corecatalog.CoreV2, error) {
	if c.Compatibility.ABI == nil {
		return corecatalog.CoreV2{}, errors.New("compatibility.abi is required for mister-rbf-recipe")
	}
	origin := corecatalog.CoreOrigin(strings.TrimSpace(c.Origin))
	if origin == "" {
		origin = corecatalog.OriginMiSTerRBF
	}
	system := strings.TrimSpace(c.System)
	familyID := strings.TrimSpace(c.FamilyID)
	if familyID == "" {
		familyID = system
	}
	reqIfaces := make([]corecatalog.InterfaceContract, 0, len(c.Compatibility.RequiredInterfaces))
	for _, iface := range c.Compatibility.RequiredInterfaces {
		reqIfaces = append(reqIfaces, corecatalog.InterfaceContract{
			ID:    strings.TrimSpace(iface.ID),
			Major: iface.Major,
			Minor: iface.Minor,
		})
	}
	sort.Slice(reqIfaces, func(i, j int) bool { return reqIfaces[i].ID < reqIfaces[j].ID })

	rbfSHA := strings.TrimSpace(c.RBFSHA256)
	rbfSize := c.RBFSize
	var rbfBytes []byte
	if strings.TrimSpace(c.RBFFile) != "" {
		var err error
		rbfBytes, err = readRegularBounded(p.resolvePath(c.RBFFile), corepackage.MaxPayloadSize)
		if err != nil {
			return corecatalog.CoreV2{}, fmt.Errorf("rbf_file: %w", err)
		}
		sum := sha256.Sum256(rbfBytes)
		actualSHA := hex.EncodeToString(sum[:])
		actualSize := int64(len(rbfBytes))
		if rbfSHA != "" && rbfSHA != actualSHA {
			return corecatalog.CoreV2{}, fmt.Errorf("rbf_sha256 %s does not match %s (%s)", rbfSHA, c.RBFFile, actualSHA)
		}
		if rbfSize != 0 && rbfSize != actualSize {
			return corecatalog.CoreV2{}, fmt.Errorf("rbf_size %d does not match %s (%d)", rbfSize, c.RBFFile, actualSize)
		}
		rbfSHA = actualSHA
		rbfSize = actualSize
	}

	entry := corecatalog.CoreV2{
		CoreID:       strings.TrimSpace(c.CoreID),
		System:       system,
		FamilyID:     familyID,
		Label:        strings.TrimSpace(c.Label),
		Description:  strings.TrimSpace(c.Description),
		CoreClass:    corecatalog.CoreClass(strings.TrimSpace(c.CoreClass)),
		SystemGroup:  strings.TrimSpace(c.SystemGroup),
		Origin:       origin,
		Standing:     corecatalog.CoreStanding(strings.TrimSpace(c.Standing)),
		ReleaseScope: corecatalog.ReleaseScope(strings.TrimSpace(c.ReleaseScope)),
		Presentation: c.Presentation,
		Source:       c.Source,
		Credits:      c.Credits,
		Version:      strings.TrimSpace(c.Version),
		License:      strings.TrimSpace(c.License),
		Homepage:     strings.TrimSpace(c.Homepage),
		ReleaseNotes: c.ReleaseNotes,
		Icon:         iconRef,
		Compatibility: corecatalog.CompatibilityV2{
			Platform:           strings.TrimSpace(c.Compatibility.Platform),
			ProgrammingProfile: strings.TrimSpace(c.Compatibility.ProgrammingProfile),
			ABI: corecatalog.ABIContract{
				ID:    strings.TrimSpace(c.Compatibility.ABI.ID),
				Major: c.Compatibility.ABI.Major,
				Minor: c.Compatibility.ABI.Minor,
			},
			RequiredInterfaces: reqIfaces,
		},
		MediaProfile: media,
		Artifact: corecatalog.ArtifactV2{
			Kind:            corecatalog.ArtifactMiSTerRBFRecipe,
			UpstreamURL:     strings.TrimSpace(c.UpstreamURL),
			MirrorURLs:      nonEmptyStrings(c.MirrorURLs),
			RBFSHA256:       rbfSHA,
			RBFSize:         rbfSize,
			TargetDevice:    strings.TrimSpace(c.TargetDevice),
			BuildRepository: strings.TrimSpace(c.BuildRepository),
			BuildRevision:   strings.TrimSpace(c.BuildRevision),
			Toolchain:       strings.TrimSpace(c.Toolchain),
		},
	}

	if rbfBytes != nil {
		if _, _, err := corecatalog.WrapMiSTerRBF(entry, rbfBytes); err != nil {
			return corecatalog.CoreV2{}, fmt.Errorf("verify mister-rbf-recipe wrap: %w", err)
		}
	}
	return entry, nil
}

func (p *publisher) buildRoom(r RoomSpec) (corecatalog.RoomV2, error) {
	hasArchive := strings.TrimSpace(r.Archive) != ""
	hasDir := strings.TrimSpace(r.Dir) != ""
	if hasArchive == hasDir {
		return corecatalog.RoomV2{}, errors.New("set exactly one of archive or dir")
	}

	var snapshotPath, shaHex string
	var size int64
	if hasDir {
		dirPath := p.resolvePath(r.Dir)
		info, err := os.Lstat(dirPath)
		if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return corecatalog.RoomV2{}, errors.New("dir must be a regular non-symlink directory")
		}
		tmpZip, err := os.CreateTemp(p.tempDir, "room-*.zip")
		if err != nil {
			return corecatalog.RoomV2{}, err
		}
		snapshotPath = tmpZip.Name()
		_ = tmpZip.Close()
		if err := rooms.Export(dirPath, snapshotPath); err != nil {
			return corecatalog.RoomV2{}, fmt.Errorf("export room dir: %w", err)
		}
		shaHex, size, err = hashFile(snapshotPath, maxRoomZipBytes)
		if err != nil {
			return corecatalog.RoomV2{}, err
		}
	} else {
		var err error
		// Snapshot the archive before validation and staging so concurrent edits
		// cannot split validated bytes from the published blob.
		snapshotPath, shaHex, size, err = snapshotRegularFile(p.resolvePath(r.Archive), p.tempDir, maxRoomZipBytes)
		if err != nil {
			return corecatalog.RoomV2{}, fmt.Errorf("archive: %w", err)
		}
	}

	installRoot, err := os.MkdirTemp(p.tempDir, "room-check-")
	if err != nil {
		return corecatalog.RoomV2{}, err
	}
	var pack rooms.Pack
	wantID := strings.TrimSpace(r.ID)
	if wantID != "" {
		pack, err = rooms.InstallExpected(installRoot, snapshotPath, wantID)
	} else {
		pack, err = rooms.Install(installRoot, snapshotPath)
	}
	if err != nil {
		return corecatalog.RoomV2{}, fmt.Errorf("validate room pack: %w", err)
	}

	blob := p.stageSnapshotBlob(snapshotPath, shaHex, size, ".zip")
	previews, err := p.stagePreviews(r.PreviewImages)
	if err != nil {
		return corecatalog.RoomV2{}, err
	}

	id := wantID
	if id == "" {
		id = pack.ID
	}
	title := strings.TrimSpace(r.Title)
	if title == "" {
		title = strings.TrimSpace(pack.Title)
	}
	author := strings.TrimSpace(r.Author)
	if author == "" {
		author = strings.TrimSpace(pack.Author)
	}
	desc := r.Description
	if strings.TrimSpace(desc) == "" {
		desc = pack.Description
	}
	minUI := r.MinUIAPI
	if minUI == 0 {
		minUI = 1
	}

	return corecatalog.RoomV2{
		ID:            id,
		Title:         title,
		Author:        author,
		Version:       strings.TrimSpace(r.Version),
		MinUIAPI:      minUI,
		Description:   desc,
		PreviewImages: previews,
		URL:           p.blobURL(blob.relPath),
		SHA256:        blob.sha256,
		Size:          blob.size,
	}, nil
}

func (p *publisher) buildTheme(th ThemeSpec) (corecatalog.ThemeV2, error) {
	filePath := p.resolvePath(th.File)
	ext := strings.ToLower(filepath.Ext(filePath))
	if ext != ".toml" && ext != ".json" {
		return corecatalog.ThemeV2{}, fmt.Errorf("theme file %q must have .toml or .json extension", th.File)
	}
	data, err := readRegularBounded(filePath, maxThemeBytes)
	if err != nil {
		return corecatalog.ThemeV2{}, fmt.Errorf("theme file: %w", err)
	}
	decoded, err := theme.Decode(bytes.NewReader(data), ext)
	if err != nil {
		return corecatalog.ThemeV2{}, fmt.Errorf("validate theme: %w", err)
	}

	// Keep the exact .toml/.json extension so RemoteClient/catalogmanager
	// picks the matching parser when installing the downloaded blob.
	blob := p.stageBytesBlob(data, ext)
	previews, err := p.stagePreviews(th.PreviewImages)
	if err != nil {
		return corecatalog.ThemeV2{}, err
	}

	title := strings.TrimSpace(th.Title)
	if title == "" {
		title = strings.TrimSpace(decoded.Name)
	}
	minUI := th.MinUIAPI
	if minUI == 0 {
		minUI = 1
	}

	return corecatalog.ThemeV2{
		ID:            strings.TrimSpace(th.ID),
		Title:         title,
		Author:        strings.TrimSpace(th.Author),
		Version:       strings.TrimSpace(th.Version),
		MinUIAPI:      minUI,
		Description:   th.Description,
		PreviewImages: previews,
		URL:           p.blobURL(blob.relPath),
		SHA256:        blob.sha256,
		Size:          blob.size,
	}, nil
}

func (p *publisher) buildSoftware(sw SoftwareSpec, defaultPublishedAt string) (corecatalog.SoftwareV2, error) {
	bundlePath := p.resolvePath(sw.Bundle)
	// Snapshot in a single pass while hashing so InspectBundle and final blob
	// staging operate on an immutable temp copy rather than a mutable source.
	snapshotPath, shaHex, size, err := snapshotRegularFile(bundlePath, p.tempDir, maxSoftwareSize)
	if err != nil {
		return corecatalog.SoftwareV2{}, fmt.Errorf("bundle: %w", err)
	}

	f, err := os.Open(snapshotPath)
	if err != nil {
		return corecatalog.SoftwareV2{}, err
	}
	rel, err := software.InspectBundle(io.LimitReader(f, maxSoftwareSize+1))
	closeErr := f.Close()
	if err != nil {
		return corecatalog.SoftwareV2{}, fmt.Errorf("inspect bundle: %w", err)
	}
	if closeErr != nil {
		return corecatalog.SoftwareV2{}, closeErr
	}

	id, err := matchOrDefault("id", sw.ID, rel.ID)
	if err != nil {
		return corecatalog.SoftwareV2{}, err
	}
	version, err := matchOrDefault("version", sw.Version, rel.Manifest.Version)
	if err != nil {
		return corecatalog.SoftwareV2{}, err
	}
	platform, err := matchOrDefault("platform", sw.Platform, rel.Manifest.Board)
	if err != nil {
		return corecatalog.SoftwareV2{}, err
	}
	publishedAt := strings.TrimSpace(sw.PublishedAt)
	if publishedAt == "" {
		publishedAt = defaultPublishedAt
	}

	blob := p.stageSnapshotBlob(snapshotPath, shaHex, size, ".tar")

	return corecatalog.SoftwareV2{
		ID:            id,
		Version:       version,
		Platform:      platform,
		PublishedAt:   publishedAt,
		ReleaseNotes:  sw.ReleaseNotes,
		AddedProfiles: nonEmptyStrings(sw.AddedProfiles),
		URL:           p.blobURL(blob.relPath),
		SHA256:        blob.sha256,
		Size:          blob.size,
	}, nil
}

func (p *publisher) buildOSImage(img OSImageSpec, defaultPublishedAt string) (corecatalog.OSImageV2, error) {
	if strings.TrimSpace(img.Descriptor) == "" || strings.TrimSpace(img.Payload) == "" {
		return corecatalog.OSImageV2{}, errors.New("descriptor and payload are required")
	}
	raw, err := readRegularBounded(p.resolvePath(img.Descriptor), corecatalog.MaxOSImageDescriptor)
	if err != nil {
		return corecatalog.OSImageV2{}, fmt.Errorf("descriptor: %w", err)
	}
	// The producer (fes-catalog-publish os-image) leaves payload.url empty:
	// only the publisher knows the blob URL. Validate runs once it is set.
	var desc corecatalog.OSImageDescriptor
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&desc); err != nil {
		return corecatalog.OSImageV2{}, fmt.Errorf("descriptor: %w", err)
	}
	if desc.FormatVersion != fmt.Sprintf("%d.%d", corecatalog.OSImageDescriptorMajor, corecatalog.OSImageDescriptorMinor) {
		return corecatalog.OSImageV2{}, fmt.Errorf("descriptor: publisher writes format_version %d.%d only", corecatalog.OSImageDescriptorMajor, corecatalog.OSImageDescriptorMinor)
	}

	payloadPath := p.resolvePath(img.Payload)
	snapshotPath, shaHex, size, err := snapshotRegularFile(payloadPath, p.tempDir, maxOSImageSize)
	if err != nil {
		return corecatalog.OSImageV2{}, fmt.Errorf("payload: %w", err)
	}
	if shaHex != desc.Payload.SHA256 || size != desc.Payload.Size {
		return corecatalog.OSImageV2{}, fmt.Errorf("payload %s (%d bytes) is not the descriptor's %s (%d bytes)", shaHex, size, desc.Payload.SHA256, desc.Payload.Size)
	}
	ext := ".img"
	if desc.Payload.Kind == corecatalog.PayloadDualBootFIT {
		ext = ".itb"
		// Size is bounded by the descriptor check below and the snapshot.
		if size > corecatalog.MaxDualBootFITSize {
			return corecatalog.OSImageV2{}, errors.New("descriptor: dual-boot FIT exceeds 16 MiB")
		}
		fit, err := os.ReadFile(snapshotPath)
		if err == nil {
			err = checkDualBootFIT(fit)
		}
		if err != nil {
			return corecatalog.OSImageV2{}, fmt.Errorf("payload: %w", err)
		}
	}
	payload := p.stageSnapshotBlob(snapshotPath, shaHex, size, ext)
	desc.Payload.URL = p.blobURL(payload.relPath)
	if err := desc.Validate(); err != nil {
		return corecatalog.OSImageV2{}, fmt.Errorf("descriptor: %w", err)
	}
	encoded, err := json.Marshal(desc)
	if err != nil {
		return corecatalog.OSImageV2{}, err
	}
	descBlob := p.stageBytesBlob(encoded, ".json")

	id := strings.TrimSpace(img.ID)
	if id == "" {
		id = desc.Platform + "-" + desc.Version
	}
	publishedAt := strings.TrimSpace(img.PublishedAt)
	if publishedAt == "" {
		publishedAt = defaultPublishedAt
	}
	return corecatalog.OSImageV2{
		ID:           id,
		Version:      desc.Version,
		Platform:     desc.Platform,
		PublishedAt:  publishedAt,
		ReleaseNotes: img.ReleaseNotes,
		URL:          p.blobURL(descBlob.relPath),
		SHA256:       descBlob.sha256,
		Size:         descBlob.size,
	}, nil
}
