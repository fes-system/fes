//go:build linux && !android

package catalog

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"

	"github.com/fes-system/fes/sources/software/protocol"
)

const (
	chdV5HeaderBytes = 124
	chdCDUnitBytes   = pceSectorBytes + 96 // Raw sector plus CD subcode.
)

func checkPceCHD(source *os.File) error {
	var header [chdV5HeaderBytes]byte
	if _, err := source.ReadAt(header[:], 0); err != nil {
		return fmt.Errorf("read CHD header: %w", err)
	}
	if string(header[:8]) != "MComprHD" ||
		binary.BigEndian.Uint32(header[8:12]) != chdV5HeaderBytes ||
		binary.BigEndian.Uint32(header[12:16]) != 5 ||
		binary.BigEndian.Uint32(header[60:64]) != chdCDUnitBytes {
		return errors.New("expected a standalone version 5 CD CHD")
	}
	var noParent [20]byte
	if [20]byte(header[104:124]) != noParent {
		return errors.New("parent-dependent CHDs are unsupported")
	}
	size := binary.BigEndian.Uint64(header[32:40])
	hunk := binary.BigEndian.Uint32(header[56:60])
	if size == 0 || size%chdCDUnitBytes != 0 ||
		size/chdCDUnitBytes > uint64((protocol.PceCDMaxBytes-pceSystemCardBytes)/pceSectorBytes) ||
		hunk == 0 || hunk%chdCDUnitBytes != 0 || hunk > 1<<20 {
		return errors.New("CHD disc geometry exceeds the PC Engine CD limits")
	}
	return nil
}

func openPceCHD(ctx context.Context, libraryRoot, discPath, systemCard string, kind rawCDKind) (*PceCDImage, error) {
	root, err := os.OpenRoot(libraryRoot)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	source, err := openPceRegular(root, discPath)
	if err != nil {
		return nil, err
	}
	defer source.Close()
	if err := checkPceCHD(source); err != nil {
		return nil, err
	}
	chdman, err := exec.LookPath("chdman")
	if err != nil {
		return nil, ErrPceCHDUnavailable
	}
	prlimit, err := exec.LookPath("prlimit")
	if err != nil {
		return nil, ErrPceCHDUnavailable
	}
	dir, err := os.MkdirTemp("", "fogcast-pce-chd-")
	if err != nil {
		return nil, err
	}
	// Linux keeps the decoded BIN readable through the image's open files
	// after the private extraction directory is removed.
	defer os.RemoveAll(dir)
	limit := strconv.FormatInt(protocol.PceCDMaxBytes, 10)
	cmd := exec.CommandContext(ctx, prlimit, "--fsize="+limit+":"+limit, "--",
		chdman, "extractcd", "-i", "/proc/self/fd/3", "-o", "disc.cue", "-ob", "disc.bin")
	cmd.Dir = dir
	cmd.ExtraFiles = []*os.File{source}
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("could not extract CD CHD: %w", err)
	}
	return openPceCue(ctx, dir, "disc.cue", systemCard, kind)
}
