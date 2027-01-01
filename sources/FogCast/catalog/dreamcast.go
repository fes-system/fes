package catalog

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/fes-system/fes/sources/software/dreamcast"
)

// Other Dreamcast formats remain catalog-only until a drive supports them.
func IsDreamcastImage(name string) bool {
	ext := path.Ext(name)
	return strings.EqualFold(ext, ".gdi") || strings.EqualFold(ext, ".chd")
}

// ReadDreamcastFirmware reads the BIOS or flash of size bytes that name is, or
// that lies in it when it is a ZIP.
func ReadDreamcastFirmware(name string, size int64) ([]byte, error) {
	f, err := os.OpenFile(name, os.O_RDONLY|pceOpenNonblock, 0)
	if err != nil {
		return nil, errors.New("cannot open Dreamcast firmware")
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return nil, errors.New("cannot open Dreamcast firmware")
	}
	source := io.Reader(f)
	if st.Size() != size {
		archive, err := zip.NewReader(f, st.Size())
		if err != nil {
			return nil, errDreamcastFirmware
		}
		i := slices.IndexFunc(archive.File, func(member *zip.File) bool {
			return member.Mode().IsRegular() && member.UncompressedSize64 == uint64(size)
		})
		if i < 0 {
			return nil, errDreamcastFirmware
		}
		member, err := archive.File[i].Open()
		if err != nil {
			return nil, errors.New("cannot read Dreamcast firmware")
		}
		defer member.Close()
		source = member
	}
	data := make([]byte, size)
	if _, err := io.ReadFull(source, data); err != nil {
		return nil, errors.New("cannot read Dreamcast firmware")
	}
	return data, nil
}

var errDreamcastFirmware = errors.New("Dreamcast requires a 2 MiB BIOS and optional 128 KiB flash")

// OpenDreamcast creates a single read-only staging stream. No host path crosses
// the wire. An empty discPath selects the BIOS menu. As with OpenPsxCD, Digest
// is empty and SourceKey finds the kit's copy: a disc is about 1 GB unpacked.
// The flash in the stream gets the disc's region; the player's file stays as it is.
func OpenDreamcast(libraryRoot, discPath, bios, flash string) (_ *PceCDImage, resultErr error) {
	image := &PceCDImage{}
	defer func() {
		if resultErr != nil {
			_ = image.Close()
		}
	}()
	header := make([]byte, dreamcast.HeaderSize)
	copy(header, "FESGDI1\x00")
	firmware := bytes.Repeat([]byte{0xff}, dreamcast.BIOSSize+dreamcast.FlashSize)
	readFirmware := func(name string, dst []byte) error {
		data, err := ReadDreamcastFirmware(name, int64(len(dst)))
		copy(dst, data)
		return err
	}
	if err := readFirmware(bios, firmware[:dreamcast.BIOSSize]); err != nil {
		return nil, err
	}
	if flash != "" {
		if err := readFirmware(flash, firmware[dreamcast.BIOSSize:]); err != nil {
			return nil, err
		}
	}

	var openTrack func(i int) io.Reader
	var tracks []dreamcast.Track
	if discPath != "" {
		if !IsDreamcastImage(discPath) {
			return nil, errors.New("select a Dreamcast GDI or GD-ROM CHD disc")
		}
		root, err := os.OpenRoot(libraryRoot)
		if err != nil {
			return nil, errors.New("Dreamcast library is unavailable")
		}
		defer root.Close()
		dir, err := root.OpenRoot(path.Dir(discPath))
		if err != nil {
			return nil, errors.New("Dreamcast disc folder is unavailable")
		}
		defer dir.Close()
		open := func(name string) (*os.File, error) {
			info, err := dir.Lstat(name)
			if err != nil || !info.Mode().IsRegular() {
				return nil, errors.New("Dreamcast requires regular disc and track files")
			}
			f, err := openPceRegular(dir, name)
			if err != nil {
				return nil, errors.New("cannot open Dreamcast disc file")
			}
			return f, nil
		}
		source, err := open(path.Base(discPath))
		if err != nil {
			return nil, err
		}
		image.files = append(image.files, source)
		if strings.EqualFold(path.Ext(discPath), ".chd") {
			st, errStat := source.Stat()
			if errStat != nil {
				return nil, errors.New("cannot inspect Dreamcast CHD")
			}
			tracks, openTrack, err = dreamcast.OpenCHD(source, st.Size())
		} else {
			var body []byte
			body, err = io.ReadAll(io.LimitReader(source, dreamcast.MaxGDIBytes+1))
			if err != nil {
				return nil, errors.New("cannot read Dreamcast GDI")
			}
			files := make(map[string]io.ReaderAt)
			tracks, err = dreamcast.ParseGDI(body, func(name string) (int64, error) {
				f, err := open(name)
				if err != nil {
					return 0, err
				}
				image.files = append(image.files, f)
				files[name] = f
				st, err := f.Stat()
				if err != nil {
					return 0, errors.New("cannot inspect Dreamcast track")
				}
				return st.Size(), nil
			})
			openTrack = func(i int) io.Reader {
				t := tracks[i]
				return io.NewSectionReader(files[t.Name], t.Offset, int64(t.End-t.Start)*int64(t.Stride))
			}
		}
		if err != nil {
			return nil, err
		}
	}

	if len(tracks) > 2 {
		sector := make([]byte, tracks[2].Stride)
		if _, err := io.ReadFull(openTrack(2), sector); err != nil {
			return nil, errors.New("cannot read the Dreamcast disc")
		}
		areas := dreamcast.DiscAreas(sector)
		version := dreamcast.BIOSVersion(firmware[dreamcast.BIOSTitleOffset:][:dreamcast.BIOSTitleSize])
		if areas != "" && !strings.Contains(areas, "J") && dreamcast.JapanOnly(version) {
			return nil, errors.New("your Dreamcast BIOS starts Japanese discs only, and this disc is from another region: add a US or European BIOS, such as version 1.01d")
		}
		dreamcast.SetFlashRegion(firmware[dreamcast.BIOSSize:], areas)
	}

	// Little-endian count, reserved word, then 16 bytes per track. Sectors
	// follow firmware in TOC order, independent of how the GDI shared files.
	binary.LittleEndian.PutUint32(header[8:], uint32(len(tracks)))
	image.Size = int64(len(header) + len(firmware))
	for i, t := range tracks {
		row := header[16*(i+1):]
		binary.LittleEndian.PutUint32(row, t.Start)
		binary.LittleEndian.PutUint32(row[4:], t.End)
		binary.LittleEndian.PutUint32(row[8:], t.Control)
		binary.LittleEndian.PutUint32(row[12:], t.Stride)
		image.Size += int64(t.End-t.Start) * int64(t.Stride)
	}
	padding := make([]byte, (-image.Size)&511)
	image.Size += int64(len(padding))
	if image.Size > dreamcast.MaxImageBytes {
		return nil, errors.New("Dreamcast image exceeds 2 GiB")
	}
	image.headBytes = int64(len(header) + len(firmware))
	image.open = func() io.Reader {
		parts := []io.Reader{bytes.NewReader(header), bytes.NewReader(firmware)}
		for i := range tracks {
			parts = append(parts, openTrack(i))
		}
		return io.MultiReader(append(parts, bytes.NewReader(padding))...)
	}
	image.Reader = image.open()
	return image, nil
}
