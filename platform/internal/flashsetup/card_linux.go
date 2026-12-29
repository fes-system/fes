package flashsetup

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// Device is the driver's /dev/fes-flash-setup.
type Device struct{ file *os.File }

// OpenDevice opens the driver for reading and writing.
func OpenDevice(path string) (*Device, error) {
	file, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	return &Device{file}, nil
}

// Close lets go of the flash.
func (d *Device) Close() error { return d.file.Close() }

// ReadBlock implements Flash.
func (d *Device) ReadBlock(block int, to []byte) error {
	n, err := unix.Pread(int(d.file.Fd()), to, int64(block)*blockSize)
	if err == nil && n != blockSize {
		err = io.ErrUnexpectedEOF
	}
	return err
}

// WriteBlock implements Flash. The driver reads the block back and compares.
func (d *Device) WriteBlock(block int, data []byte) error {
	n, err := unix.Pwrite(int(d.file.Fd()), data, int64(block)*blockSize)
	if err == nil && n != blockSize {
		err = io.ErrShortWrite
	}
	return err
}

// Card is the directory for backups on the card's FAT partition.
type Card struct{ Directory string }

// Unknown implements Backup.
func (c Card) Unknown() (found []string) {
	paths, _ := filepath.Glob(filepath.Join(c.Directory, unknownName("*")))
	for _, path := range paths {
		sha := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(path), "flash-"), ".bin")
		if len(sha) == 64 {
			found = append(found, sha)
		}
	}
	return found
}

// Load implements Backup.
func (c Card) Load(name, sha string) ([]byte, error) {
	file, err := os.Open(filepath.Join(c.Directory, name))
	if err != nil {
		return nil, err
	}
	defer file.Close()
	// Read the card itself, not the copy in memory.
	_ = unix.Fadvise(int(file.Fd()), 0, 0, unix.FADV_DONTNEED)
	data, err := io.ReadAll(io.LimitReader(file, flashSize+1))
	if err != nil {
		return nil, err
	}
	if len(data) != flashSize || digest(data) != sha {
		return nil, errors.New("the saved copy is damaged")
	}
	return data, nil
}

// Save implements Backup. An intact copy from an earlier try is kept.
func (c Card) Save(name string, data []byte, sha string) error {
	if _, err := c.Load(name, sha); err == nil {
		return nil
	}
	if err := os.MkdirAll(c.Directory, 0o755); err != nil {
		return err
	}
	if err := writeFile(filepath.Join(c.Directory, name), data); err != nil {
		return err
	}
	if _, err := c.Load(name, sha); err != nil {
		return fmt.Errorf("read back: %w", err)
	}
	return nil
}

// writeFile replaces a file so that a power cut leaves the old or the new one.
func writeFile(path string, data []byte) error {
	temporary := path + ".new"
	file, err := os.OpenFile(temporary, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, err = file.Write(data)
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(temporary, path)
	}
	if err != nil {
		os.Remove(temporary)
		return err
	}
	directory, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer directory.Close()
	// Not only this directory: its own entry in its parent can be new too.
	return unix.Syncfs(int(directory.Fd()))
}

const requestText = `FES flash setup, for a board without a network
==============================================

FES has to change the board's start-up memory (flash) once.
Until then the board starts only Terasic's own software.
The old contents are saved on this card first, in the folder fes.

To allow the change, replace no with yes in one of the two lines below, save
this file, put the card back in the board and switch it on.

For a new board, with Terasic's own contents:

INSTALL = no

For a board on which other software has changed the start-up memory. That
software may not start any more then:

REPLACE = no

Do not switch the board off while its light marked HPS_LED blinks fast.
When HPS_LED stays on, switch the power off and on again.

Last result: %s
`

// Request is what the user allowed in the file on the card. The two are apart,
// so that a yes for a new board never replaces another project's contents.
type Request struct{ Install, Replace bool }

// ReadRequest reads the answers and changes nothing. No file is no answer.
func ReadRequest(path string) (Request, error) {
	request, _, err := readRequest(path)
	return request, err
}

// Offer makes the file with the questions if it is missing, or if it is an older
// one without the second question.
func Offer(path string) error {
	request, asksBoth, err := readRequest(path)
	if err != nil || asksBoth || request.Install || Pending(path) {
		return err
	}
	return WriteResult(path, "nothing done yet")
}

func readRequest(path string) (request Request, asksBoth bool, err error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return request, false, nil
	}
	if err != nil || len(data) > 64<<10 {
		return request, true, err
	}
	for _, line := range strings.Split(string(data), "\n") {
		key, value, found := strings.Cut(line, "=")
		if !found {
			continue
		}
		yes := strings.EqualFold(strings.TrimSpace(value), "yes")
		switch strings.ToLower(strings.TrimSpace(key)) {
		case "install":
			request.Install = yes
		case "replace":
			request.Replace, asksBoth = yes, true
		}
	}
	return request, asksBoth, nil
}

// TakeRequest reads the answers and sets them back to no, so one yes starts one
// change.
func TakeRequest(path string) (Request, error) {
	request, err := ReadRequest(path)
	if err != nil {
		return Request{}, err
	}
	if request == (Request{}) {
		return request, Offer(path)
	}
	if err := WriteResult(path, started); err != nil {
		return Request{}, err
	}
	return request, nil
}

const started = "started, not finished"

// Begin notes on the card that a change is starting.
func Begin(path string) error { return WriteResult(path, started) }

// Pending says whether the last change ended without an answer.
func Pending(path string) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	_, last, _ := strings.Cut(string(data), "Last result: ")
	for _, open := range []string{started, string(Broken), string(NoReply)} {
		if strings.HasPrefix(last, open) {
			return true
		}
	}
	return false
}

// WriteResult writes the file with the answers no and the last result.
func WriteResult(path, result string) error {
	text := fmt.Sprintf(requestText, result)
	return writeFile(path, []byte(strings.ReplaceAll(text, "\n", "\r\n")))
}

// StartedFPGAFirst says whether this start began with the FPGA. Then the start
// script switched off the FPGA manager in the device tree, whose status is at
// path. The flash can say otherwise already: a change counts from the next time
// that the power is switched on.
func StartedFPGAFirst(path string) bool {
	status, err := os.ReadFile(path)
	return err == nil && string(status) == "disabled\x00"
}
