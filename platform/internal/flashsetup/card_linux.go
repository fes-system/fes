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

// Card is the backup file on the card's FAT partition.
type Card struct{ Path string }

// Load implements Backup.
func (c Card) Load(sha string) ([]byte, error) {
	file, err := os.Open(c.Path)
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
func (c Card) Save(data []byte, sha string) error {
	if _, err := c.Load(sha); err == nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(c.Path), 0o755); err != nil {
		return err
	}
	if err := writeFile(c.Path, data); err != nil {
		return err
	}
	if _, err := c.Load(sha); err != nil {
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
The old contents are saved on this card first, in fes/factory-flash.bin.

To allow the change, replace no with yes in the next line, save this file,
put the card back in the board and switch it on.

INSTALL = no

Do not switch the board off while its light marked HPS_LED blinks fast.
When HPS_LED stays on, switch the power off and on again.

Last result: %s
`

// TakeRequest says whether the user allowed the change in the file on the
// card. It sets the answer back to no first, so one yes starts one change.
func TakeRequest(path string) (bool, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, WriteResult(path, "nothing done yet")
	}
	if err != nil || len(data) > 64<<10 {
		return false, err
	}
	answer := false
	for _, line := range strings.Split(string(data), "\n") {
		key, value, found := strings.Cut(line, "=")
		if found && strings.EqualFold(strings.TrimSpace(key), "install") {
			answer = strings.EqualFold(strings.TrimSpace(value), "yes")
		}
	}
	if !answer {
		return false, nil
	}
	return true, WriteResult(path, started)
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

// WriteResult writes the file with the answer no and the last result.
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
