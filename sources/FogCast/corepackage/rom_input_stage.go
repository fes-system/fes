package corepackage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
)

// StageROMInput independently links all inputs before publishing private files.
// The original package and composition remain separate from the programmed RBF.
func StageROMInput(ctx context.Context, root string, size int64, reader io.Reader) (Staged, error) {
	if ctx == nil || reader == nil || size < 1 || size > MaxROMInputSize {
		return Staged{}, errors.New("invalid ROM input staging request")
	}
	if err := ctx.Err(); err != nil {
		return Staged{}, err
	}
	data := make([]byte, int(size)+1)
	n, err := io.ReadFull(&contextReader{ctx: ctx, reader: reader}, data)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return Staged{}, err
	}
	if int64(n) != size {
		return Staged{}, errors.New("ROM input size mismatch")
	}
	return StageROMInputBytes(ctx, root, data[:n])
}

// StageROMInputBytes validates and stages an owned envelope without copying it.
// The caller keeps data immutable until return; published files own independent
// bytes afterward, including the source receipt and initial disk.
func StageROMInputBytes(ctx context.Context, root string, data []byte) (Staged, error) {
	return stageROMInput(ctx, root, data, nil)
}

// StageROMInputSpooled stages a spooled envelope and publishes the spool
// itself as input.tar.
func StageROMInputSpooled(ctx context.Context, root string, in *SpooledInput) (Staged, error) {
	return stageROMInput(ctx, root, in.Bytes(), in)
}

func stageROMInput(ctx context.Context, root string, data []byte, spool *SpooledInput) (Staged, error) {
	if ctx == nil || len(data) < 1 || len(data) > MaxROMInputSize {
		return Staged{}, errors.New("invalid ROM input staging request")
	}
	prepared, err := readPreparedROMInput(ctx, data)
	if err != nil {
		return Staged{}, err
	}
	linked, err := linkPreparedROMInput(ctx, prepared, prepared.receipt)
	if err != nil {
		return Staged{}, err
	}
	in := prepared.input
	identity, programmed := linked.identity, linked.programmed
	var staged Staged
	switch {
	case linked.parts != nil:
		staged, err = stagePartsBundle(ctx, root, *linked.parts, &linked.inspection)
	case linked.bundle != nil:
		staged, err = stageCompositionBundle(ctx, root, *linked.bundle, &linked.inspection)
	case linked.slots != nil:
		staged, err = stageSlotCompositionBundle(ctx, root, *linked.slots, &linked.inspection)
	default:
		staged, err = stageArchive(ctx, root, in.Package, &linked.inspection)
	}
	if err != nil {
		return Staged{}, err
	}
	success := false
	defer func() {
		if !success {
			_ = staged.Cleanup()
		}
	}()
	handle, err := os.OpenRoot(root)
	if err != nil {
		return Staged{}, err
	}
	defer handle.Close()
	info, err := handle.Stat(".")
	if err != nil || !os.SameFile(info, staged.rootInfo) {
		return Staged{}, errors.New("ROM staging root changed")
	}
	name := "rom-link-" + staged.publication
	if err = handle.Mkdir(name, 0700); err != nil {
		return Staged{}, err
	}
	retained, err := handle.Lstat(name)
	if err != nil {
		return Staged{}, err
	}
	staged.companions = append(staged.companions, Staged{root: root, rootInfo: info, publication: name, publicationInfo: retained})
	encoded, err := json.Marshal(identity)
	if err != nil {
		return Staged{}, err
	}
	if err = writeInput(handle, filepath.Join(name, "input.tar"), data, spool); err != nil {
		return Staged{}, err
	}
	delivered, content := "programmed.rbf", programmed
	if linked.firmware != nil {
		delivered, content = "firmware.rom", linked.firmware
	}
	files := map[string][]byte{delivered: content, "identity.json": encoded}
	if in.InitialMedia != nil {
		files["initial-media.st"] = in.InitialMedia.Bytes
	}
	for file, content := range files {
		if err = ctx.Err(); err != nil {
			return Staged{}, err
		}
		if err = writePrivate(handle, filepath.Join(name, file), content); err != nil {
			return Staged{}, err
		}
	}
	if err = handle.Chmod(name, 0500); err != nil {
		return Staged{}, err
	}
	if err = ctx.Err(); err != nil {
		return Staged{}, err
	}
	staged.InitialMedia = stagedInitialMedia(in.InitialMedia, filepath.Join(root, name, "initial-media.st"))
	staged.ROMLink = &identity
	if linked.firmware != nil {
		staged.FirmwarePath = filepath.Join(root, name, delivered)
	} else {
		staged.ProgrammedPath = filepath.Join(root, name, delivered)
	}
	success = true
	return staged, nil
}

func adoptROMInput(handle *os.Root, staged *Staged) error {
	name := "rom-link-" + staged.publication
	info, err := handle.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm() != 0500 {
		return errors.New("invalid ROM publication")
	}
	child, err := handle.OpenRoot(name)
	if err != nil {
		return err
	}
	defer child.Close()
	opened, err := child.Stat(".")
	if err != nil || !os.SameFile(info, opened) {
		return errors.New("ROM publication changed")
	}
	directory, err := child.Open(".")
	if err != nil {
		return err
	}
	entries, err := directory.ReadDir(-1)
	directory.Close()
	if err != nil || (len(entries) != 3 && len(entries) != 4) {
		return errors.New("invalid ROM publication members")
	}
	expected := map[string]int64{"input.tar": MaxROMInputSize, "identity.json": 4096, "programmed.rbf": MaxPayloadSize, "firmware.rom": MaxUploadedFirmwareSize, "initial-media.st": AtariStGeometryMaxBytes}
	files := map[string][]byte{}
	for _, entry := range entries {
		limit, ok := expected[entry.Name()]
		if !ok {
			return errors.New("unexpected ROM publication member")
		}
		member, statErr := child.Lstat(entry.Name())
		if statErr != nil || member.Mode().Perm() != 0400 {
			return errors.New("ROM publication member must be immutable and private")
		}
		files[entry.Name()], err = readRootMember(child, entry.Name(), limit)
		if err != nil {
			return err
		}
	}
	var inspection Inspection
	var programmed, firmware []byte
	var bundle *CompositionBundle
	var slots *SlotCompositionBundle
	var parts *PartsBundle
	var identity any
	var initial *InitialMedia
	if IsROMInputV2(files["input.tar"]) {
		prepared, readErr := readPreparedROMInputV2(files["input.tar"])
		if readErr != nil {
			return readErr
		}
		linked, linkErr := linkPreparedROMInputV2(context.Background(), prepared)
		if linkErr != nil {
			return linkErr
		}
		inspection, programmed, bundle, parts = linked.inspection, linked.programmed, linked.bundle, linked.parts
		links := linked.identity
		identity = links
		staged.ROMLinks = &links
	} else {
		prepared, readErr := readPreparedROMInput(context.Background(), files["input.tar"])
		if readErr != nil {
			return readErr
		}
		initial = prepared.input.InitialMedia
		linked, linkErr := linkPreparedROMInput(context.Background(), prepared, prepared.receipt)
		if linkErr != nil {
			return linkErr
		}
		inspection, programmed, bundle, slots, parts = linked.inspection, linked.programmed, linked.bundle, linked.slots, linked.parts
		firmware = linked.firmware
		link := linked.identity
		identity = link
		staged.ROMLink = &link
	}
	if err != nil {
		return err
	}
	disk, diskPresent := files["initial-media.st"]
	if (initial != nil) != diskPresent || (initial != nil && !bytes.Equal(initial.Bytes, disk)) {
		return errors.New("retained initial disk differs from ROM input")
	}
	if inspection.PackageID != staged.PackageID {
		return errors.New("retained ROM package differs from publication")
	}
	encoded, err := json.Marshal(identity)
	if err != nil {
		return err
	}
	// One delivered file: the linked bitstream, or an upload package's source.
	delivered, content := "programmed.rbf", programmed
	if firmware != nil {
		delivered, content = "firmware.rom", firmware
	}
	_, linkedPresent := files["programmed.rbf"]
	_, sourcePresent := files["firmware.rom"]
	if !bytes.Equal(encoded, files["identity.json"]) || linkedPresent == sourcePresent || !bytes.Equal(content, files[delivered]) {
		return errors.New("retained ROM identity or delivered bytes differ from independently linked input")
	}
	if (bundle == nil) != (staged.Composition == nil) {
		return errors.New("retained ROM expansion differs from publication")
	}
	if bundle != nil && bundle.Composition != *staged.Composition {
		return errors.New("retained ROM composition differs from publication")
	}
	if (slots == nil) != (staged.SlotComposition == nil) ||
		(slots != nil && !equalSlotComposition(slots.Composition, *staged.SlotComposition)) {
		return errors.New("retained ROM slot composition differs from publication")
	}
	if (parts == nil) != (staged.PartsComposition == nil) || (parts != nil && !reflect.DeepEqual(parts.Composition, *staged.PartsComposition)) {
		return errors.New("retained ROM parts composition differs from publication")
	}

	after, err := handle.Lstat(name)
	if err != nil || !os.SameFile(info, after) {
		return errors.New("ROM publication changed while adopting")
	}
	staged.companions = append(staged.companions, Staged{root: staged.root, rootInfo: staged.rootInfo, publication: name, publicationInfo: info})
	staged.InitialMedia = stagedInitialMedia(initial, filepath.Join(staged.root, name, "initial-media.st"))
	if firmware != nil {
		staged.FirmwarePath = filepath.Join(staged.root, name, delivered)
	} else {
		staged.ProgrammedPath = filepath.Join(staged.root, name, delivered)
	}
	return nil
}
