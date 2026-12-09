package appliancedata

import (
	"encoding/binary"
	"errors"
	"strings"

	"github.com/fes-system/fes/sources/software/appliance/blockprobe"
)

const (
	ext4SuperOffset = 1024
	ext4MagicOffset = 56
	ext4Magic       = 0xEF53
	ext4LabelOffset = 120
	ext4LabelLength = 16
)

func readExt4Label(path string) (string, error) {
	buf := make([]byte, ext4SuperOffset+ext4LabelOffset+ext4LabelLength)
	if err := blockprobe.ReadFullAt(path, buf, 0, blockprobe.OpenTimeout); err != nil {
		return "", err
	}
	return ext4LabelFromSuperblock(buf)
}

func ext4LabelFromSuperblock(buf []byte) (string, error) {
	need := ext4SuperOffset + ext4LabelOffset + ext4LabelLength
	if len(buf) < need {
		return "", errors.New("ext4 superblock is truncated")
	}
	magic := binary.LittleEndian.Uint16(buf[ext4SuperOffset+ext4MagicOffset:])
	if magic != ext4Magic {
		return "", errors.New("device is not ext4")
	}
	label := buf[ext4SuperOffset+ext4LabelOffset : ext4SuperOffset+ext4LabelOffset+ext4LabelLength]
	return strings.TrimRight(string(label), "\x00"), nil
}
