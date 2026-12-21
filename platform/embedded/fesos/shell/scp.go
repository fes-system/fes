// SPDX-License-Identifier: GPL-3.0-or-later

package shell

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"strconv"
	"strings"
)

const streamChunkSize = 32 << 10

func (s *Session) cmdSCP(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	var sink, source, recursive, preserve, dirTarget bool
	var targets []string

	for _, a := range args {
		if len(a) > 1 && a[0] == '-' && len(targets) == 0 {
			if a == "--" {
				continue
			}
			for _, flag := range a[1:] {
				switch flag {
				case 't':
					sink = true
				case 'f':
					source = true
				case 'r':
					recursive = true
				case 'p':
					preserve = true
				case 'd':
					dirTarget = true
				case 'v', 'q':
					// Accepted and ignored for client compatibility.
				default:
					fmt.Fprintf(stderr, "scp: unsupported flag -%c\n", flag)
					return 1
				}
			}
			continue
		}
		targets = append(targets, a)
	}

	if s.cfg.FS == nil {
		fmt.Fprintln(stderr, "scp: no filesystem mounted")
		return 1
	}
	if sink == source || len(targets) == 0 {
		fmt.Fprintln(stderr, "usage: scp -t|-f [-r] [-p] [-d] <path>")
		return 1
	}
	if sink {
		if !s.cfg.FS.Writable() {
			sendSCPError(stdout, "read-only filesystem")
			fmt.Fprintln(stderr, "scp: read-only filesystem")
			return 1
		}
		if err := s.scpSink(ctx, targets[0], dirTarget, stdin, stdout); err != nil {
			fmt.Fprintf(stderr, "scp: %v\n", err)
			return 1
		}
		return 0
	}
	if err := s.scpSource(ctx, targets, recursive, preserve, stdin, stdout); err != nil {
		fmt.Fprintf(stderr, "scp: %v\n", err)
		return 1
	}
	return 0
}

func sendSCPAck(w io.Writer) error {
	_, err := w.Write([]byte{0})
	return err
}

func sendSCPError(w io.Writer, msg string) {
	msg = strings.ReplaceAll(msg, "\n", " ")
	msg = strings.ReplaceAll(msg, "\r", " ")
	_, _ = fmt.Fprintf(w, "\x01scp: %s\n", msg)
}

func expectSCPAck(r *bufio.Reader) error {
	b, err := r.ReadByte()
	if err != nil {
		return err
	}
	switch b {
	case 0:
		return nil
	case 1, 2:
		line, _ := r.ReadString('\n')
		return fmt.Errorf("%s", strings.TrimSpace(line))
	default:
		return fmt.Errorf("unexpected scp ack byte 0x%02x", b)
	}
}

func validSCPName(name string) bool {
	return name != "" && name != "." && name != ".." &&
		!strings.ContainsAny(name, "/\\\x00")
}

func (s *Session) scpSink(ctx context.Context, rawTarget string, dirTarget bool, stdin io.Reader, stdout io.Writer) error {
	targetDisplay, targetFS, err := ResolvePath(s.cwd, rawTarget)
	if err != nil {
		sendSCPError(stdout, err.Error())
		return err
	}
	targetIsDir := dirTarget || targetDisplay == "/"
	if !targetIsDir {
		if info, statErr := s.cfg.FS.Stat(targetFS); statErr == nil && info.IsDir() {
			targetIsDir = true
		} else if dirTarget && errors.Is(statErr, fs.ErrNotExist) {
			sendSCPError(stdout, "target directory does not exist")
			return fmt.Errorf("target directory %q does not exist", targetDisplay)
		}
	}

	if err := sendSCPAck(stdout); err != nil {
		return err
	}

	br := bufio.NewReaderSize(stdin, 4096)
	var dirStack []string
	var pendingDir string

	currentDirFS := func() string {
		if len(dirStack) > 0 {
			return dirStack[len(dirStack)-1]
		}
		return targetFS
	}

	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		kind, err := br.ReadByte()
		if err != nil {
			if err == io.EOF {
				if len(dirStack) > 0 {
					return errors.New("unexpected EOF inside directory transfer")
				}
				return nil
			}
			return err
		}
		line, err := br.ReadString('\n')
		if err != nil && kind != 0 {
			return err
		}
		line = strings.TrimRight(line, "\r\n")

		switch kind {
		case 0x01, 0x02:
			return fmt.Errorf("remote error: %s", line)
		case 'T':
			// Preserve timestamps not stored by generic VFS; acknowledge.
			if err := sendSCPAck(stdout); err != nil {
				return err
			}
		case 'E':
			if len(dirStack) == 0 {
				sendSCPError(stdout, "unexpected E directive")
				return errors.New("unexpected E directive")
			}
			dirStack = dirStack[:len(dirStack)-1]
			pendingDir = ""
			if err := sendSCPAck(stdout); err != nil {
				return err
			}
		case 'D':
			fields := strings.SplitN(line, " ", 3)
			if len(fields) != 3 || !validSCPName(fields[2]) {
				sendSCPError(stdout, "invalid directory header")
				return fmt.Errorf("invalid D header %q", line)
			}
			var nextDir string
			base := currentDirFS()
			if base == "." {
				nextDir = fields[2]
			} else {
				nextDir = path.Join(base, fields[2])
			}
			if !targetIsDir && len(dirStack) == 0 {
				nextDir = targetFS
			}
			if err := s.cfg.FS.MkdirAll(ctx, nextDir); err != nil {
				sendSCPError(stdout, err.Error())
				return err
			}
			if err := s.cfg.FS.Flush(); err != nil {
				sendSCPError(stdout, err.Error())
				return err
			}
			dirStack = append(dirStack, nextDir)
			pendingDir = nextDir
			if err := sendSCPAck(stdout); err != nil {
				return err
			}
		case 'C':
			fields := strings.SplitN(line, " ", 3)
			if len(fields) != 3 || !validSCPName(fields[2]) {
				sendSCPError(stdout, "invalid file header")
				return fmt.Errorf("invalid C header %q", line)
			}
			size, err := strconv.ParseInt(fields[1], 10, 64)
			if err != nil || size < 0 {
				sendSCPError(stdout, "invalid file size")
				return fmt.Errorf("invalid file size %q", fields[1])
			}
			if size > s.maxWriteBytes() {
				sendSCPError(stdout, fmt.Sprintf("file exceeds max write size (%d bytes)", s.maxWriteBytes()))
				return ErrTooLarge
			}
			var destFS string
			if len(dirStack) > 0 {
				base := pendingDir
				if base == "" {
					base = currentDirFS()
				}
				destFS = path.Join(base, fields[2])
			} else if targetIsDir {
				if targetFS == "." {
					destFS = fields[2]
				} else {
					destFS = path.Join(targetFS, fields[2])
				}
			} else {
				destFS = targetFS
			}
			if !fs.ValidPath(destFS) || destFS == "." {
				sendSCPError(stdout, "invalid destination path")
				return fmt.Errorf("invalid destination %q", destFS)
			}
			if err := sendSCPAck(stdout); err != nil {
				return err
			}
			data := make([]byte, size)
			if size > 0 {
				if _, err := io.ReadFull(br, data); err != nil {
					return err
				}
			}
			if err := expectSCPAck(br); err != nil {
				return err
			}
			if err := s.cfg.FS.ReplaceFile(ctx, destFS, data); err != nil {
				sendSCPError(stdout, err.Error())
				return err
			}
			if err := s.cfg.FS.Flush(); err != nil {
				sendSCPError(stdout, err.Error())
				return err
			}
			if err := sendSCPAck(stdout); err != nil {
				return err
			}
		default:
			sendSCPError(stdout, "unsupported directive")
			return fmt.Errorf("unsupported scp directive %q", kind)
		}
	}
}

func (s *Session) scpSource(ctx context.Context, targets []string, recursive, preserve bool, stdin io.Reader, stdout io.Writer) error {
	br := bufio.NewReaderSize(stdin, 256)
	if err := expectSCPAck(br); err != nil {
		return err
	}
	for _, rawTarget := range targets {
		display, fsPath, err := ResolvePath(s.cwd, rawTarget)
		if err != nil {
			sendSCPError(stdout, err.Error())
			return err
		}
		info, err := s.cfg.FS.Stat(fsPath)
		if err != nil {
			sendSCPError(stdout, err.Error())
			return err
		}
		if info.IsDir() {
			if !recursive {
				msg := fmt.Sprintf("%s: not a regular file", display)
				sendSCPError(stdout, msg)
				return errors.New(msg)
			}
			base := path.Base(display)
			if display == "/" {
				base = "root"
			}
			if err := s.scpSendDir(ctx, fsPath, base, preserve, br, stdout); err != nil {
				return err
			}
			continue
		}
		if err := s.scpSendFile(ctx, fsPath, info, preserve, br, stdout); err != nil {
			return err
		}
	}
	return nil
}

func (s *Session) scpSendDir(ctx context.Context, fsPath, name string, preserve bool, br *bufio.Reader, stdout io.Writer) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(stdout, "D0755 0 %s\n", name); err != nil {
		return err
	}
	if err := expectSCPAck(br); err != nil {
		return err
	}
	entries, err := s.cfg.FS.ReadDir(fsPath)
	if err != nil {
		sendSCPError(stdout, err.Error())
		return err
	}
	for _, entry := range entries {
		childPath := entry.Name()
		if fsPath != "." {
			childPath = path.Join(fsPath, entry.Name())
		}
		info, err := entry.Info()
		if err != nil {
			sendSCPError(stdout, err.Error())
			return err
		}
		if info.IsDir() {
			if err := s.scpSendDir(ctx, childPath, entry.Name(), preserve, br, stdout); err != nil {
				return err
			}
		} else {
			if err := s.scpSendFile(ctx, childPath, info, preserve, br, stdout); err != nil {
				return err
			}
		}
	}
	if _, err := io.WriteString(stdout, "E\n"); err != nil {
		return err
	}
	return expectSCPAck(br)
}

func (s *Session) scpSendFile(ctx context.Context, fsPath string, info fs.FileInfo, preserve bool, br *bufio.Reader, stdout io.Writer) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if preserve {
		sec := info.ModTime().Unix()
		if sec < 0 {
			sec = 0
		}
		if _, err := fmt.Fprintf(stdout, "T%d 0 %d 0\n", sec, sec); err != nil {
			return err
		}
		if err := expectSCPAck(br); err != nil {
			return err
		}
	}
	f, err := s.cfg.FS.Open(fsPath)
	if err != nil {
		sendSCPError(stdout, err.Error())
		return err
	}
	defer f.Close()

	size := info.Size()
	if _, err := fmt.Fprintf(stdout, "C0644 %d %s\n", size, info.Name()); err != nil {
		return err
	}
	if err := expectSCPAck(br); err != nil {
		return err
	}
	buf := make([]byte, streamChunkSize)
	var written int64
	for written < size {
		if err := ctx.Err(); err != nil {
			return err
		}
		toRead := len(buf)
		if rem := size - written; rem < int64(toRead) {
			toRead = int(rem)
		}
		n, readErr := f.Read(buf[:toRead])
		if n > 0 {
			if _, wErr := stdout.Write(buf[:n]); wErr != nil {
				return wErr
			}
			written += int64(n)
		}
		if readErr != nil {
			if readErr == io.EOF {
				break
			}
			return readErr
		}
	}
	for written < size {
		zero := make([]byte, min(int64(len(buf)), size-written))
		if _, wErr := stdout.Write(zero); wErr != nil {
			return wErr
		}
		written += int64(len(zero))
	}
	if err := sendSCPAck(stdout); err != nil {
		return err
	}
	return expectSCPAck(br)
}
