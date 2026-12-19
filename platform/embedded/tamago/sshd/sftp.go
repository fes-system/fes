// SPDX-License-Identifier: GPL-3.0-or-later

package sshd

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/fes-system/fes/platform/embedded/tamago/shell"
)

// Minimal pure-Go SFTP v3 (draft-ietf-secsh-filexfer-02) server so OpenSSH 9+
// scp and sftp clients work out of the box without any external dependencies.
const (
	sftpVersion = 3

	sftpMaxPacket = 1 << 20
	sftpMaxHandles = 16

	sshFXPInit     = 1
	sshFXPVersion  = 2
	sshFXPOpen     = 3
	sshFXPClose    = 4
	sshFXPRead     = 5
	sshFXPWrite    = 6
	sshFXPLstat    = 7
	sshFXPFstat    = 8
	sshFXPSetstat  = 9
	sshFXPFsetstat = 10
	sshFXPOpendir  = 11
	sshFXPReaddir  = 12
	sshFXPRemove   = 13
	sshFXPMkdir    = 14
	sshFXPRmdir    = 15
	sshFXPRealpath = 16
	sshFXPStat     = 17
	sshFXPRename   = 18

	sshFXPStatus = 101
	sshFXPHandle = 102
	sshFXPData   = 103
	sshFXPName   = 104
	sshFXPAttrs  = 105

	sshFXOk               = 0
	sshFXEOF              = 1
	sshFXNoSuchFile       = 2
	sshFXPermissionDenied = 3
	sshFXFailure          = 4
	sshFXBadMessage       = 5
	sshFXOpUnsupported    = 8

	sshFXFRead   = 0x00000001
	sshFXFWrite  = 0x00000002
	sshFXFAppend = 0x00000004
	sshFXFCreat  = 0x00000008
	sshFXFTrunc  = 0x00000010
	sshFXFExcl   = 0x00000020

	sshFileXferAttrSize        = 0x00000001
	sshFileXferAttrPermissions = 0x00000004
	sshFileXferAttrACModTime   = 0x00000008
)

type sftpHandle struct {
	isDir    bool
	display  string
	fsPath   string
	dirDone  bool
	writable bool
	dirty    bool
	buf      []byte
	file     fs.File
	fileOff  int64
}

func (h *sftpHandle) close() {
	if h.file != nil {
		_ = h.file.Close()
		h.file = nil
	}
}

type sftpServer struct {
	ctx      context.Context
	fs       shell.FS
	maxWrite int64
	rw       io.ReadWriter
	nextID   uint64
	handles  map[string]*sftpHandle
}

func serveSFTP(ctx context.Context, rw io.ReadWriter, fsys shell.FS, maxWrite int64) error {
	if fsys == nil {
		return errors.New("sftp: no filesystem mounted")
	}
	if maxWrite <= 0 {
		maxWrite = shell.DefaultMaxWriteBytes
	}
	s := &sftpServer{
		ctx:      ctx,
		fs:       fsys,
		maxWrite: maxWrite,
		rw:       rw,
		handles:  make(map[string]*sftpHandle),
	}
	defer func() {
		for k, h := range s.handles {
			h.close()
			delete(s.handles, k)
		}
	}()

	var lenBuf [4]byte
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := io.ReadFull(rw, lenBuf[:]); err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
		pktLen := binary.BigEndian.Uint32(lenBuf[:])
		if pktLen == 0 || pktLen > sftpMaxPacket {
			return fmt.Errorf("sftp: invalid packet length %d", pktLen)
		}
		pkt := make([]byte, pktLen)
		if _, err := io.ReadFull(rw, pkt); err != nil {
			return err
		}
		if err := s.handlePacket(pkt); err != nil {
			return err
		}
	}
}

func (s *sftpServer) allocHandle(h *sftpHandle) (string, error) {
	if len(s.handles) >= sftpMaxHandles {
		return "", errors.New("too many open handles")
	}
	s.nextID++
	id := strconv.FormatUint(s.nextID, 10)
	s.handles[id] = h
	return id, nil
}

func (s *sftpServer) writePacket(pktType byte, payload []byte) error {
	var hdr [5]byte
	binary.BigEndian.PutUint32(hdr[:4], uint32(1+len(payload)))
	hdr[4] = pktType
	if _, err := s.rw.Write(hdr[:]); err != nil {
		return err
	}
	if len(payload) > 0 {
		if _, err := s.rw.Write(payload); err != nil {
			return err
		}
	}
	return nil
}

func (s *sftpServer) sendStatus(reqID, code uint32, msg string) error {
	var b bytes.Buffer
	appendUint32(&b, reqID)
	appendUint32(&b, code)
	appendString(&b, msg)
	appendString(&b, "")
	return s.writePacket(sshFXPStatus, b.Bytes())
}

func (s *sftpServer) sendError(reqID uint32, err error) error {
	code := uint32(sshFXFailure)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		code = sshFXNoSuchFile
	case errors.Is(err, shell.ErrReadOnly), errors.Is(err, fs.ErrPermission):
		code = sshFXPermissionDenied
	}
	return s.sendStatus(reqID, code, err.Error())
}

func (s *sftpServer) sendHandle(reqID uint32, id string) error {
	var b bytes.Buffer
	appendUint32(&b, reqID)
	appendString(&b, id)
	return s.writePacket(sshFXPHandle, b.Bytes())
}

func (s *sftpServer) sendAttrs(reqID uint32, info fs.FileInfo) error {
	var b bytes.Buffer
	appendUint32(&b, reqID)
	appendAttrs(&b, info)
	return s.writePacket(sshFXPAttrs, b.Bytes())
}

func (s *sftpServer) handlePacket(pkt []byte) error {
	pktType := pkt[0]
	r := pkt[1:]
	if pktType == sshFXPInit {
		var b bytes.Buffer
		appendUint32(&b, sftpVersion)
		return s.writePacket(sshFXPVersion, b.Bytes())
	}
	reqID, r, ok := readUint32(r)
	if !ok {
		return errors.New("sftp: truncated request id")
	}

	switch pktType {
	case sshFXPRealpath:
		raw, _, ok := readString(r)
		if !ok {
			return s.sendStatus(reqID, sshFXBadMessage, "bad realpath")
		}
		disp, _, err := shell.ResolvePath("/", raw)
		if err != nil {
			return s.sendError(reqID, err)
		}
		var b bytes.Buffer
		appendUint32(&b, reqID)
		appendUint32(&b, 1)
		appendString(&b, disp)
		appendString(&b, disp)
		appendUint32(&b, 0) // empty attrs
		return s.writePacket(sshFXPName, b.Bytes())

	case sshFXPStat, sshFXPLstat:
		raw, _, ok := readString(r)
		if !ok {
			return s.sendStatus(reqID, sshFXBadMessage, "bad stat")
		}
		_, fsPath, err := shell.ResolvePath("/", raw)
		if err != nil {
			return s.sendError(reqID, err)
		}
		info, err := s.fs.Stat(fsPath)
		if err != nil {
			return s.sendError(reqID, err)
		}
		return s.sendAttrs(reqID, info)

	case sshFXPFstat:
		id, _, ok := readString(r)
		if !ok {
			return s.sendStatus(reqID, sshFXBadMessage, "bad fstat")
		}
		h, ok := s.handles[id]
		if !ok {
			return s.sendStatus(reqID, sshFXFailure, "invalid handle")
		}
		if h.writable {
			info := synthInfo{name: path.Base(h.display), size: int64(len(h.buf)), modTime: time.Now().UTC()}
			return s.sendAttrs(reqID, info)
		}
		info, err := s.fs.Stat(h.fsPath)
		if err != nil {
			return s.sendError(reqID, err)
		}
		return s.sendAttrs(reqID, info)

	case sshFXPSetstat, sshFXPFsetstat:
		// Accept metadata updates as no-ops so scp -p succeeds cleanly.
		return s.sendStatus(reqID, sshFXOk, "")

	case sshFXPOpendir:
		raw, _, ok := readString(r)
		if !ok {
			return s.sendStatus(reqID, sshFXBadMessage, "bad opendir")
		}
		disp, fsPath, err := shell.ResolvePath("/", raw)
		if err != nil {
			return s.sendError(reqID, err)
		}
		info, err := s.fs.Stat(fsPath)
		if err != nil {
			return s.sendError(reqID, err)
		}
		if !info.IsDir() {
			return s.sendStatus(reqID, sshFXFailure, "not a directory")
		}
		id, err := s.allocHandle(&sftpHandle{isDir: true, display: disp, fsPath: fsPath})
		if err != nil {
			return s.sendStatus(reqID, sshFXFailure, err.Error())
		}
		return s.sendHandle(reqID, id)

	case sshFXPReaddir:
		id, _, ok := readString(r)
		if !ok {
			return s.sendStatus(reqID, sshFXBadMessage, "bad readdir")
		}
		h, ok := s.handles[id]
		if !ok || !h.isDir {
			return s.sendStatus(reqID, sshFXFailure, "invalid directory handle")
		}
		if h.dirDone {
			return s.sendStatus(reqID, sshFXEOF, "EOF")
		}
		entries, err := s.fs.ReadDir(h.fsPath)
		if err != nil {
			return s.sendError(reqID, err)
		}
		h.dirDone = true
		var b bytes.Buffer
		appendUint32(&b, reqID)
		appendUint32(&b, uint32(len(entries)))
		for _, e := range entries {
			info, infoErr := e.Info()
			if infoErr != nil {
				info = synthInfo{name: e.Name(), isDir: e.IsDir()}
			}
			appendString(&b, e.Name())
			appendString(&b, longName(e.Name(), info))
			appendAttrs(&b, info)
		}
		return s.writePacket(sshFXPName, b.Bytes())

	case sshFXPOpen:
		raw, r, ok := readString(r)
		if !ok {
			return s.sendStatus(reqID, sshFXBadMessage, "bad open path")
		}
		flags, _, ok := readUint32(r)
		if !ok {
			return s.sendStatus(reqID, sshFXBadMessage, "bad open flags")
		}
		disp, fsPath, err := shell.ResolvePath("/", raw)
		if err != nil {
			return s.sendError(reqID, err)
		}
		isWrite := flags&(sshFXFWrite|sshFXFAppend|sshFXFCreat|sshFXFTrunc) != 0
		if isWrite {
			if !s.fs.Writable() {
				return s.sendStatus(reqID, sshFXPermissionDenied, "read-only filesystem")
			}
			if fsPath == "." {
				return s.sendStatus(reqID, sshFXFailure, "cannot open root for writing")
			}
			existing, statErr := s.fs.Stat(fsPath)
			exists := statErr == nil
			if exists && existing.IsDir() {
				return s.sendStatus(reqID, sshFXFailure, "is a directory")
			}
			if exists && flags&sshFXFExcl != 0 && flags&sshFXFCreat != 0 {
				return s.sendStatus(reqID, sshFXFailure, "file already exists")
			}
			if !exists && flags&sshFXFCreat == 0 {
				return s.sendStatus(reqID, sshFXNoSuchFile, "file does not exist")
			}
			var buf []byte
			if exists && flags&sshFXFTrunc == 0 {
				if existing.Size() > s.maxWrite {
					return s.sendStatus(reqID, sshFXFailure, shell.ErrTooLarge.Error())
				}
				buf, err = s.fs.ReadFile(fsPath)
				if err != nil {
					return s.sendError(reqID, err)
				}
			}
			h := &sftpHandle{
				display:  disp,
				fsPath:   fsPath,
				writable: true,
				dirty:    flags&(sshFXFCreat|sshFXFTrunc) != 0,
				buf:      buf,
			}
			id, err := s.allocHandle(h)
			if err != nil {
				return s.sendStatus(reqID, sshFXFailure, err.Error())
			}
			return s.sendHandle(reqID, id)
		}
		f, err := s.fs.Open(fsPath)
		if err != nil {
			return s.sendError(reqID, err)
		}
		id, err := s.allocHandle(&sftpHandle{display: disp, fsPath: fsPath, file: f})
		if err != nil {
			_ = f.Close()
			return s.sendStatus(reqID, sshFXFailure, err.Error())
		}
		return s.sendHandle(reqID, id)

	case sshFXPRead:
		id, r, ok := readString(r)
		if !ok {
			return s.sendStatus(reqID, sshFXBadMessage, "bad read handle")
		}
		offset, r, ok := readUint64(r)
		if !ok {
			return s.sendStatus(reqID, sshFXBadMessage, "bad read offset")
		}
		length, _, ok := readUint32(r)
		if !ok {
			return s.sendStatus(reqID, sshFXBadMessage, "bad read length")
		}
		h, ok := s.handles[id]
		if !ok || h.isDir {
			return s.sendStatus(reqID, sshFXFailure, "invalid read handle")
		}
		if length > 64<<10 {
			length = 64 << 10
		}
		if h.writable {
			if offset >= uint64(len(h.buf)) {
				return s.sendStatus(reqID, sshFXEOF, "EOF")
			}
			end := min(offset+uint64(length), uint64(len(h.buf)))
			return s.sendData(reqID, h.buf[offset:end])
		}
		buf := make([]byte, length)
		var n int
		var readErr error
		if ra, ok := h.file.(io.ReaderAt); ok {
			n, readErr = ra.ReadAt(buf, int64(offset))
		} else if seeker, ok := h.file.(io.Seeker); ok {
			if int64(offset) != h.fileOff {
				if _, err := seeker.Seek(int64(offset), io.SeekStart); err != nil {
					return s.sendError(reqID, err)
				}
				h.fileOff = int64(offset)
			}
			n, readErr = h.file.Read(buf)
			h.fileOff += int64(n)
		} else {
			if int64(offset) < h.fileOff {
				_ = h.file.Close()
				f, err := s.fs.Open(h.fsPath)
				if err != nil {
					return s.sendError(reqID, err)
				}
				h.file = f
				h.fileOff = 0
			}
			if skip := int64(offset) - h.fileOff; skip > 0 {
				sk, err := io.CopyN(io.Discard, h.file, skip)
				h.fileOff += sk
				if err == io.EOF {
					return s.sendStatus(reqID, sshFXEOF, "EOF")
				}
				if err != nil {
					return s.sendError(reqID, err)
				}
			}
			n, readErr = h.file.Read(buf)
			h.fileOff += int64(n)
		}
		if n == 0 && readErr == io.EOF {
			return s.sendStatus(reqID, sshFXEOF, "EOF")
		}
		if n == 0 && readErr != nil {
			return s.sendError(reqID, readErr)
		}
		return s.sendData(reqID, buf[:n])

	case sshFXPWrite:
		id, r, ok := readString(r)
		if !ok {
			return s.sendStatus(reqID, sshFXBadMessage, "bad write handle")
		}
		offset, r, ok := readUint64(r)
		if !ok {
			return s.sendStatus(reqID, sshFXBadMessage, "bad write offset")
		}
		data, _, ok := readBytes(r)
		if !ok {
			return s.sendStatus(reqID, sshFXBadMessage, "bad write data")
		}
		h, ok := s.handles[id]
		if !ok || !h.writable {
			return s.sendStatus(reqID, sshFXPermissionDenied, "handle not writable")
		}
		end := int64(offset) + int64(len(data))
		if int64(offset) < 0 || end < 0 || end > s.maxWrite {
			return s.sendStatus(reqID, sshFXFailure, shell.ErrTooLarge.Error())
		}
		if end > int64(len(h.buf)) {
			grown := make([]byte, end)
			copy(grown, h.buf)
			h.buf = grown
		}
		copy(h.buf[offset:], data)
		h.dirty = true
		return s.sendStatus(reqID, sshFXOk, "")

	case sshFXPClose:
		id, _, ok := readString(r)
		if !ok {
			return s.sendStatus(reqID, sshFXBadMessage, "bad close handle")
		}
		h, ok := s.handles[id]
		if !ok {
			return s.sendStatus(reqID, sshFXFailure, "invalid handle")
		}
		delete(s.handles, id)
		defer h.close()
		if h.writable && h.dirty {
			if err := s.fs.ReplaceFile(s.ctx, h.fsPath, h.buf); err != nil {
				return s.sendError(reqID, err)
			}
			if err := s.fs.Flush(); err != nil {
				return s.sendError(reqID, err)
			}
		}
		return s.sendStatus(reqID, sshFXOk, "")

	case sshFXPRemove:
		raw, _, ok := readString(r)
		if !ok {
			return s.sendStatus(reqID, sshFXBadMessage, "bad remove")
		}
		if !s.fs.Writable() {
			return s.sendStatus(reqID, sshFXPermissionDenied, "read-only filesystem")
		}
		_, fsPath, err := shell.ResolvePath("/", raw)
		if err != nil {
			return s.sendError(reqID, err)
		}
		if s.isProtected(fsPath) {
			return s.sendStatus(reqID, sshFXPermissionDenied, "protected path")
		}
		if err := s.fs.RemoveFile(s.ctx, fsPath); err != nil {
			return s.sendError(reqID, err)
		}
		if err := s.fs.Flush(); err != nil {
			return s.sendError(reqID, err)
		}
		return s.sendStatus(reqID, sshFXOk, "")

	case sshFXPMkdir:
		raw, _, ok := readString(r)
		if !ok {
			return s.sendStatus(reqID, sshFXBadMessage, "bad mkdir")
		}
		if !s.fs.Writable() {
			return s.sendStatus(reqID, sshFXPermissionDenied, "read-only filesystem")
		}
		_, fsPath, err := shell.ResolvePath("/", raw)
		if err != nil {
			return s.sendError(reqID, err)
		}
		if err := s.fs.MkdirAll(s.ctx, fsPath); err != nil {
			return s.sendError(reqID, err)
		}
		if err := s.fs.Flush(); err != nil {
			return s.sendError(reqID, err)
		}
		return s.sendStatus(reqID, sshFXOk, "")

	case sshFXPRmdir:
		raw, _, ok := readString(r)
		if !ok {
			return s.sendStatus(reqID, sshFXBadMessage, "bad rmdir")
		}
		if !s.fs.Writable() {
			return s.sendStatus(reqID, sshFXPermissionDenied, "read-only filesystem")
		}
		_, fsPath, err := shell.ResolvePath("/", raw)
		if err != nil {
			return s.sendError(reqID, err)
		}
		if s.isProtected(fsPath) {
			return s.sendStatus(reqID, sshFXPermissionDenied, "protected path")
		}
		if err := s.fs.RemoveDir(s.ctx, fsPath); err != nil {
			return s.sendError(reqID, err)
		}
		if err := s.fs.Flush(); err != nil {
			return s.sendError(reqID, err)
		}
		return s.sendStatus(reqID, sshFXOk, "")

	case sshFXPRename:
		oldRaw, r, ok := readString(r)
		if !ok {
			return s.sendStatus(reqID, sshFXBadMessage, "bad rename src")
		}
		newRaw, _, ok := readString(r)
		if !ok {
			return s.sendStatus(reqID, sshFXBadMessage, "bad rename dst")
		}
		if !s.fs.Writable() {
			return s.sendStatus(reqID, sshFXPermissionDenied, "read-only filesystem")
		}
		_, oldFS, err := shell.ResolvePath("/", oldRaw)
		if err != nil {
			return s.sendError(reqID, err)
		}
		_, newFS, err := shell.ResolvePath("/", newRaw)
		if err != nil {
			return s.sendError(reqID, err)
		}
		if s.isProtected(oldFS) {
			return s.sendStatus(reqID, sshFXPermissionDenied, "protected path")
		}
		if err := s.fs.Rename(s.ctx, oldFS, newFS); err != nil {
			return s.sendError(reqID, err)
		}
		if err := s.fs.Flush(); err != nil {
			return s.sendError(reqID, err)
		}
		return s.sendStatus(reqID, sshFXOk, "")

	default:
		return s.sendStatus(reqID, sshFXOpUnsupported, "unsupported operation")
	}
}

func (s *sftpServer) isProtected(fsPath string) bool {
	if fsPath == "." || fsPath == "" {
		return true
	}
	if pr, ok := s.fs.(interface{ IsProtectedRoot(string) bool }); ok {
		return pr.IsProtectedRoot(fsPath)
	}
	return false
}

func (s *sftpServer) sendData(reqID uint32, data []byte) error {
	var b bytes.Buffer
	appendUint32(&b, reqID)
	appendUint32(&b, uint32(len(data)))
	b.Write(data)
	return s.writePacket(sshFXPData, b.Bytes())
}

func appendUint32(b *bytes.Buffer, v uint32) {
	var tmp [4]byte
	binary.BigEndian.PutUint32(tmp[:], v)
	b.Write(tmp[:])
}

func appendString(b *bytes.Buffer, s string) {
	appendUint32(b, uint32(len(s)))
	b.WriteString(s)
}

func appendAttrs(b *bytes.Buffer, info fs.FileInfo) {
	flags := uint32(sshFileXferAttrSize | sshFileXferAttrPermissions | sshFileXferAttrACModTime)
	appendUint32(b, flags)
	var sizeBuf [8]byte
	binary.BigEndian.PutUint64(sizeBuf[:], uint64(max(info.Size(), 0)))
	b.Write(sizeBuf[:])
	mode := uint32(0o100644)
	if info.IsDir() {
		mode = 0o040755
	}
	appendUint32(b, mode)
	ts := uint32(0)
	if t := info.ModTime(); !t.IsZero() && t.Unix() > 0 {
		ts = uint32(t.Unix())
	}
	appendUint32(b, ts) // atime
	appendUint32(b, ts) // mtime
}

func longName(name string, info fs.FileInfo) string {
	perm := "-rw-r--r--"
	if info.IsDir() {
		perm = "drwxr-xr-x"
	}
	ts := info.ModTime().UTC().Format("Jan _2 15:04")
	return fmt.Sprintf("%s 1 fes fes %10d %s %s", perm, info.Size(), ts, strings.ReplaceAll(name, "\n", " "))
}

func readUint32(b []byte) (uint32, []byte, bool) {
	if len(b) < 4 {
		return 0, nil, false
	}
	return binary.BigEndian.Uint32(b[:4]), b[4:], true
}

func readUint64(b []byte) (uint64, []byte, bool) {
	if len(b) < 8 {
		return 0, nil, false
	}
	return binary.BigEndian.Uint64(b[:8]), b[8:], true
}

func readBytes(b []byte) ([]byte, []byte, bool) {
	n, rest, ok := readUint32(b)
	if !ok || uint64(n) > uint64(len(rest)) {
		return nil, nil, false
	}
	return rest[:n], rest[n:], true
}

func readString(b []byte) (string, []byte, bool) {
	data, rest, ok := readBytes(b)
	if !ok {
		return "", nil, false
	}
	return string(data), rest, true
}

type synthInfo struct {
	name    string
	isDir   bool
	size    int64
	modTime time.Time
}

func (i synthInfo) Name() string { return i.name }
func (i synthInfo) Size() int64  { return i.size }
func (i synthInfo) Mode() fs.FileMode {
	if i.isDir {
		return fs.ModeDir | 0o755
	}
	return 0o644
}
func (i synthInfo) ModTime() time.Time { return i.modTime }
func (i synthInfo) IsDir() bool        { return i.isDir }
func (i synthInfo) Sys() any           { return nil }
