package catalogpublish

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/internal/bundledfirmware"
	"github.com/fes-system/fes/sources/software/internal/startergame"
)

// Verify checks a published directory's canonical index.json, Ed25519 signature, core options,
// optional channel, and optionally every local relative blob referenced by the index.
func Verify(ctx context.Context, opts VerifyOptions) (VerifyResult, error) {
	if ctx == nil {
		return VerifyResult{}, errors.New("catalogpublish: context is required")
	}
	if err := ctx.Err(); err != nil {
		return VerifyResult{}, err
	}
	if len(opts.PublicKey) != ed25519.PublicKeySize {
		return VerifyResult{}, errors.New("catalogpublish: invalid ed25519 public key")
	}
	dir := strings.TrimSpace(opts.Dir)
	if dir == "" {
		return VerifyResult{}, errors.New("catalogpublish: catalog directory is required")
	}

	root, err := os.OpenRoot(dir)
	if err != nil {
		return VerifyResult{}, err
	}
	defer root.Close()

	raw, err := readRootRegularBounded(root, "index.json", corecatalog.MaxIndexV2Size)
	if err != nil {
		return VerifyResult{}, err
	}
	sig, err := readRootRegularBounded(root, "index.json.sig", maxSigBytes)
	if err != nil {
		return VerifyResult{}, err
	}

	indexKey := opts.PublicKey
	var channelKey *corecatalog.ChannelKeyV1
	if opts.Delegated {
		cert, err := readRootRegularBounded(root, corecatalog.ChannelKeyFile, maxSigBytes)
		if err != nil {
			return VerifyResult{}, err
		}
		certSig, err := readRootRegularBounded(root, corecatalog.ChannelKeySigFile, maxSigBytes)
		if err != nil {
			return VerifyResult{}, err
		}
		claimed, err := corecatalog.DecodeChannelKey(cert)
		if err != nil {
			return VerifyResult{}, err
		}
		ck, err := corecatalog.VerifyChannelKey(cert, string(certSig), opts.PublicKey, claimed.SourceID, claimed.Channel)
		if err != nil {
			return VerifyResult{}, err
		}
		channelKey, indexKey = &ck, ck.PublicKey()
	}
	idx, err := corecatalog.VerifyIndexV2(raw, string(sig), indexKey)
	if err != nil {
		return VerifyResult{}, err
	}
	if channelKey != nil && (idx.PublisherID != channelKey.SourceID || idx.Channel != channelKey.Channel) {
		return VerifyResult{}, fmt.Errorf("catalogpublish: channel key certifies %s/%s, index is %s/%s",
			channelKey.SourceID, channelKey.Channel, idx.PublisherID, idx.Channel)
	}
	canonical, err := corecatalog.CanonicalizeIndexV2(raw)
	if err != nil {
		return VerifyResult{}, err
	}
	if !bytes.Equal(bytes.TrimRight(raw, "\n"), canonical) {
		return VerifyResult{}, errors.New("catalogpublish: index.json is not canonical")
	}
	if wantCh := strings.TrimSpace(opts.Channel); wantCh != "" && idx.Channel != wantCh {
		return VerifyResult{}, fmt.Errorf("catalogpublish: index channel %q does not match expected %q", idx.Channel, wantCh)
	}

	// Feeds published before core-options.json have none.
	if _, err := root.Lstat(corecatalog.CoreOptionsFile); !errors.Is(err, os.ErrNotExist) {
		options, err := readRootRegularBounded(root, corecatalog.CoreOptionsFile, corecatalog.MaxCoreOptionsSize)
		if err != nil {
			return VerifyResult{}, err
		}
		optionsSig, err := readRootRegularBounded(root, corecatalog.CoreOptionsSigFile, maxSigBytes)
		if err != nil {
			return VerifyResult{}, err
		}
		if err := corecatalog.ApplyCoreOptions(&idx, options, string(optionsSig), indexKey); err != nil {
			return VerifyResult{}, err
		}
	}

	blobsChecked := 0
	if opts.CheckBlobs {
		blobsChecked, err = verifyLocalBlobs(ctx, root, idx)
		if err != nil {
			return VerifyResult{}, err
		}
	}

	sum := sha256.Sum256(raw)
	return VerifyResult{
		Index:        idx,
		IndexSHA256:  hex.EncodeToString(sum[:]),
		PublicKeyHex: hex.EncodeToString(opts.PublicKey),
		ChannelKey:   channelKey,
		BlobsChecked: blobsChecked,
	}, nil
}

func verifyLocalBlobs(ctx context.Context, root *os.Root, idx corecatalog.IndexV2) (int, error) {
	type checkedBlob struct {
		sha256 string
		size   int64
	}
	checked := make(map[string]checkedBlob)
	checkOne := func(rawURL, wantSHA string, wantSize int64) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if rawURL == "" || strings.HasPrefix(rawURL, "https://") {
			return nil
		}
		if prev, ok := checked[rawURL]; ok {
			if prev.sha256 != wantSHA || prev.size != wantSize {
				return fmt.Errorf("catalogpublish: blob %s referenced with conflicting digest or size", rawURL)
			}
			return nil
		}
		if err := verifyRootBlob(root, rawURL, wantSHA, wantSize); err != nil {
			return err
		}
		checked[rawURL] = checkedBlob{sha256: wantSHA, size: wantSize}
		return nil
	}
	checkPreview := func(previews []corecatalog.BlobRef) error {
		for _, pr := range previews {
			if err := checkOne(pr.URL, pr.SHA256, pr.Size); err != nil {
				return err
			}
		}
		return nil
	}

	for _, c := range idx.Cores {
		if c.Icon != nil {
			if err := checkOne(c.Icon.URL, c.Icon.SHA256, c.Icon.Size); err != nil {
				return 0, fmt.Errorf("core %s icon: %w", c.CoreID, err)
			}
		}
		if c.Artifact.Kind == corecatalog.ArtifactFCore {
			if err := checkOne(c.Artifact.URL, c.Artifact.SHA256, c.Artifact.Size); err != nil {
				return 0, fmt.Errorf("core %s artifact: %w", c.CoreID, err)
			}
			for _, vp := range c.Artifact.VideoParts {
				if err := checkOne(vp.ArchivePath, vp.ArchiveSHA256, vp.ArchiveSize); err != nil {
					return 0, fmt.Errorf("core %s video_part %s: %w", c.CoreID, vp.Profile, err)
				}
			}
		}
	}
	for _, r := range idx.Rooms {
		if err := checkPreview(r.PreviewImages); err != nil {
			return 0, fmt.Errorf("room %s preview: %w", r.ID, err)
		}
		if err := checkOne(r.URL, r.SHA256, r.Size); err != nil {
			return 0, fmt.Errorf("room %s: %w", r.ID, err)
		}
	}
	for _, th := range idx.Themes {
		if err := checkPreview(th.PreviewImages); err != nil {
			return 0, fmt.Errorf("theme %s preview: %w", th.ID, err)
		}
		if err := checkOne(th.URL, th.SHA256, th.Size); err != nil {
			return 0, fmt.Errorf("theme %s: %w", th.ID, err)
		}
	}
	for _, sw := range idx.KitSoftware {
		if err := checkOne(sw.URL, sw.SHA256, sw.Size); err != nil {
			return 0, fmt.Errorf("kit_software %s: %w", sw.ID, err)
		}
	}
	for _, img := range idx.OSImages {
		if err := checkOne(img.URL, img.SHA256, img.Size); err != nil {
			return 0, fmt.Errorf("os_image %s: %w", img.ID, err)
		}
		if strings.HasPrefix(img.URL, "https://") {
			continue
		}
		raw, err := readRootRegularBounded(root, img.URL, corecatalog.MaxOSImageDescriptor)
		if err != nil {
			return 0, fmt.Errorf("os_image %s descriptor: %w", img.ID, err)
		}
		desc, err := corecatalog.DecodeOSImageDescriptor(raw)
		if err == nil {
			err = desc.MatchesEntry(img)
		}
		if err != nil {
			return 0, fmt.Errorf("os_image %s: %w", img.ID, err)
		}
		if err := checkOne(desc.Payload.URL, desc.Payload.SHA256, desc.Payload.Size); err != nil {
			return 0, fmt.Errorf("os_image %s payload: %w", img.ID, err)
		}
	}
	for _, fw := range idx.Firmware {
		if err := checkOne(fw.URL, fw.SHA256, fw.Size); err != nil {
			return 0, fmt.Errorf("firmware %s: %w", fw.ID, err)
		}
		if strings.HasPrefix(fw.URL, "https://") {
			continue
		}
		// Unpack the archive as a kit would and hold it to its entry.
		raw, err := readRootRegularBounded(root, fw.URL, corecatalog.MaxFirmwareArchive)
		if err != nil {
			return 0, fmt.Errorf("firmware %s: %w", fw.ID, err)
		}
		if err := checkFirmwareArchive(raw, fw); err != nil {
			return 0, fmt.Errorf("firmware %s: %w", fw.ID, err)
		}
	}
	for _, game := range idx.StarterGames {
		if err := checkOne(game.URL, game.SHA256, game.Size); err != nil {
			return 0, fmt.Errorf("starter game %s: %w", game.ID, err)
		}
		if strings.HasPrefix(game.URL, "https://") {
			continue
		}
		raw, err := readRootRegularBounded(root, game.URL, corecatalog.MaxStarterGameArchive)
		if err != nil {
			return 0, fmt.Errorf("starter game %s: %w", game.ID, err)
		}
		if err := checkStarterGameArchive(raw, game); err != nil {
			return 0, fmt.Errorf("starter game %s: %w", game.ID, err)
		}
	}
	return len(checked), nil
}

func checkStarterGameArchive(raw []byte, entry corecatalog.StarterGameV2) error {
	tmp, err := os.MkdirTemp("", "fes-starter-verify-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	game, err := startergame.Extract(raw, filepath.Join(tmp, entry.ID))
	if err != nil {
		return err
	}
	return game.MatchesEntry(entry)
}

func checkFirmwareArchive(raw []byte, entry corecatalog.FirmwareV2) error {
	tmp, err := os.MkdirTemp("", "fes-firmware-verify-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	fw, err := bundledfirmware.Extract(raw, filepath.Join(tmp, entry.ID))
	if err != nil {
		return err
	}
	return fw.MatchesEntry(entry)
}

func verifyRootBlob(root *os.Root, rel, wantSHA string, wantSize int64) error {
	f, err := openRootRegular(root, rel)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != wantSize {
		return fmt.Errorf("catalogpublish: blob %s size mismatch or non-regular", rel)
	}
	h := sha256.New()
	if _, err := io.Copy(h, io.LimitReader(f, wantSize+1)); err != nil {
		return err
	}
	if hex.EncodeToString(h.Sum(nil)) != wantSHA {
		return fmt.Errorf("catalogpublish: blob %s sha256 mismatch", rel)
	}
	return nil
}

func readRootRegularBounded(root *os.Root, rel string, limit int64) ([]byte, error) {
	f, err := openRootRegular(root, rel)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("catalogpublish: %s exceeds %d byte limit", rel, limit)
	}
	return data, nil
}

func openRootRegular(root *os.Root, rel string) (*os.File, error) {
	components := strings.Split(rel, "/")
	for i := range components {
		sub := strings.Join(components[:i+1], "/")
		info, err := root.Lstat(sub)
		if err != nil {
			return nil, fmt.Errorf("catalogpublish: %s: %w", rel, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("catalogpublish: %s contains symlink component", rel)
		}
		if i < len(components)-1 && !info.IsDir() {
			return nil, fmt.Errorf("catalogpublish: %s parent is not a directory", rel)
		}
		if i == len(components)-1 && !info.Mode().IsRegular() {
			return nil, fmt.Errorf("catalogpublish: %s is not a regular file", rel)
		}
	}
	return root.Open(rel)
}

func readRegularBounded(path string, limit int64) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s must be a regular non-symlink file", path)
	}
	if info.Size() > limit {
		return nil, fmt.Errorf("%s exceeds %d byte limit", path, limit)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%s exceeds %d byte limit", path, limit)
	}
	return data, nil
}
