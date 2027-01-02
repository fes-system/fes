// SPDX-License-Identifier: GPL-3.0-or-later

package smbclient

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
)

const (
	smb2HeaderSize = 64

	smb2CmdNegotiate      uint16 = 0x0000
	smb2CmdSessionSetup   uint16 = 0x0001
	smb2CmdLogoff         uint16 = 0x0002
	smb2CmdTreeConnect    uint16 = 0x0003
	smb2CmdTreeDisconnect uint16 = 0x0004
	smb2CmdCreate         uint16 = 0x0005
	smb2CmdClose          uint16 = 0x0006
	smb2CmdRead           uint16 = 0x0008
	smb2CmdQueryDirectory uint16 = 0x000E
	smb2CmdQueryInfo      uint16 = 0x0010

	smb2FlagServerToRedir uint32 = 0x00000001

	ntStatusSuccess          uint32 = 0x00000000
	ntStatusMoreProcessing   uint32 = 0xC0000016
	ntStatusNoMoreFiles      uint32 = 0x80000006
	ntStatusObjectNameNotFnd uint32 = 0xC0000034
	ntStatusEndOfFile        uint32 = 0xC0000011
	ntStatusBadNetworkName   uint32 = 0xC00000CC

	smb2FileAttrDir    uint32 = 0x00000010
	smb2FileAttrNormal uint32 = 0x00000080

	smb2InfoFile       byte = 1
	smb2InfoFilesystem byte = 2

	smb2FileAllInfo       byte = 18
	smb2FileBasicInfo     byte = 4
	smb2FileStandardInfo  byte = 5
	smb2FileInternalInfo  byte = 6
	smb2FileNetworkOpenIn byte = 34
	smb2FileFsSizeInfo    byte = 3
	smb2FileFsFullSizeInf byte = 7
)

type miniSMBServer struct {
	ln    net.Listener
	share string
	root  string
	done  chan struct{}
	once  sync.Once
}

func startMiniSMBServer(shareName, rootDir string) (*miniSMBServer, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	s := &miniSMBServer{
		ln:    ln,
		share: strings.ToLower(shareName),
		root:  rootDir,
		done:  make(chan struct{}),
	}
	go s.serve()
	return s, nil
}

func (s *miniSMBServer) Addr() string {
	return s.ln.Addr().String()
}

func (s *miniSMBServer) Close() {
	s.once.Do(func() {
		_ = s.ln.Close()
		<-s.done
	})
}

func (s *miniSMBServer) serve() {
	defer close(s.done)
	for {
		c, err := s.ln.Accept()
		if err != nil {
			return
		}
		go s.handleConn(c)
	}
}

type miniSMBHandle struct {
	relPath string
	absPath string
	isDir   bool
	listed  bool
}

func (s *miniSMBServer) handleConn(c net.Conn) {
	defer func() { _ = c.Close() }()
	var nextFID uint64 = 1
	handles := map[uint64]*miniSMBHandle{}
	sessionStep := 0

	for {
		var lenHdr [4]byte
		if _, err := io.ReadFull(c, lenHdr[:]); err != nil {
			return
		}
		pktLen := int(lenHdr[1])<<16 | int(lenHdr[2])<<8 | int(lenHdr[3])
		if pktLen < smb2HeaderSize || pktLen > 16<<20 {
			return
		}
		pkt := make([]byte, pktLen)
		if _, err := io.ReadFull(c, pkt); err != nil {
			return
		}
		if string(pkt[0:4]) != "\xfeSMB" {
			return
		}
		cmd := binary.LittleEndian.Uint16(pkt[12:14])
		msgID := binary.LittleEndian.Uint64(pkt[24:32])
		treeID := binary.LittleEndian.Uint32(pkt[36:40])
		sessID := binary.LittleEndian.Uint64(pkt[40:48])
		body := pkt[smb2HeaderSize:]

		var status uint32
		var respBody []byte
		respSessID := sessID
		respTreeID := treeID

		switch cmd {
		case smb2CmdNegotiate:
			respBody = encodeNegotiateResp()
		case smb2CmdSessionSetup:
			respSessID = 1
			if sessionStep == 0 {
				sessionStep = 1
				status = ntStatusMoreProcessing
				respBody = encodeSessionSetupChallenge()
			} else {
				sessionStep = 2
				respBody = encodeSessionSetupAccept()
			}
		case smb2CmdLogoff:
			respBody = make([]byte, 4)
			binary.LittleEndian.PutUint16(respBody[0:2], 4)
		case smb2CmdTreeConnect:
			sharePath := decodeUTF16LE(body, 4, 6)
			wantSuffix := `\` + s.share
			if !strings.HasSuffix(strings.ToLower(sharePath), wantSuffix) {
				status = ntStatusBadNetworkName
				respBody = encodeErrorResp()
			} else {
				respTreeID = 1
				respBody = make([]byte, 16)
				binary.LittleEndian.PutUint16(respBody[0:2], 16)
				respBody[2] = 1 // disk share
			}
		case smb2CmdTreeDisconnect:
			respBody = make([]byte, 4)
			binary.LittleEndian.PutUint16(respBody[0:2], 4)
		case smb2CmdCreate:
			rel := decodeUTF16LE(body, 44, 46)
			rel = strings.ReplaceAll(strings.TrimPrefix(rel, `\`), `\`, "/")
			clean := filepath.Clean("/" + rel)
			abs := filepath.Join(s.root, filepath.FromSlash(strings.TrimPrefix(clean, "/")))
			info, err := os.Stat(abs)
			if err != nil {
				status = ntStatusObjectNameNotFnd
				respBody = encodeErrorResp()
			} else {
				fid := nextFID
				nextFID++
				handles[fid] = &miniSMBHandle{
					relPath: strings.TrimPrefix(clean, "/"),
					absPath: abs,
					isDir:   info.IsDir(),
				}
				respBody = encodeCreateResp(fid, info)
			}
		case smb2CmdClose:
			fid := binary.LittleEndian.Uint64(body[8:16])
			h := handles[fid]
			delete(handles, fid)
			var info os.FileInfo
			if h != nil {
				info, _ = os.Stat(h.absPath)
			}
			respBody = encodeCloseResp(info)
		case smb2CmdQueryInfo:
			infoType := body[2]
			infoClass := body[3]
			fid := binary.LittleEndian.Uint64(body[24:32])
			h := handles[fid]
			if h == nil {
				status = ntStatusObjectNameNotFnd
				respBody = encodeErrorResp()
				break
			}
			var payload []byte
			if infoType == smb2InfoFile {
				info, err := os.Stat(h.absPath)
				if err != nil {
					status = ntStatusObjectNameNotFnd
					respBody = encodeErrorResp()
					break
				}
				payload = encodeFileInfo(infoClass, info)
			} else if infoType == smb2InfoFilesystem {
				payload = encodeFSInfo(infoClass)
			}
			respBody = make([]byte, 8+len(payload))
			binary.LittleEndian.PutUint16(respBody[0:2], 9)
			binary.LittleEndian.PutUint16(respBody[2:4], uint16(smb2HeaderSize+8))
			binary.LittleEndian.PutUint32(respBody[4:8], uint32(len(payload)))
			copy(respBody[8:], payload)
		case smb2CmdQueryDirectory:
			fid := binary.LittleEndian.Uint64(body[8:16])
			h := handles[fid]
			if h == nil || !h.isDir {
				status = ntStatusObjectNameNotFnd
				respBody = encodeErrorResp()
				break
			}
			if h.listed {
				status = ntStatusNoMoreFiles
				respBody = encodeErrorResp()
				break
			}
			h.listed = true
			entries, err := os.ReadDir(h.absPath)
			if err != nil {
				status = ntStatusObjectNameNotFnd
				respBody = encodeErrorResp()
				break
			}
			sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
			payload := encodeDirEntries(entries)
			respBody = make([]byte, 8+len(payload))
			binary.LittleEndian.PutUint16(respBody[0:2], 9)
			binary.LittleEndian.PutUint16(respBody[2:4], uint16(smb2HeaderSize+8))
			binary.LittleEndian.PutUint32(respBody[4:8], uint32(len(payload)))
			copy(respBody[8:], payload)
		case smb2CmdRead:
			readLen := binary.LittleEndian.Uint32(body[4:8])
			off := binary.LittleEndian.Uint64(body[8:16])
			fid := binary.LittleEndian.Uint64(body[16:24])
			h := handles[fid]
			if h == nil || h.isDir {
				status = ntStatusObjectNameNotFnd
				respBody = encodeErrorResp()
				break
			}
			data, err := os.ReadFile(h.absPath)
			if err != nil {
				status = ntStatusObjectNameNotFnd
				respBody = encodeErrorResp()
				break
			}
			if off >= uint64(len(data)) {
				status = ntStatusEndOfFile
				respBody = encodeErrorResp()
				break
			}
			end := off + uint64(readLen)
			if end > uint64(len(data)) {
				end = uint64(len(data))
			}
			chunk := data[off:end]
			respBody = make([]byte, 16+len(chunk))
			binary.LittleEndian.PutUint16(respBody[0:2], 17)
			respBody[2] = byte(smb2HeaderSize + 16)
			binary.LittleEndian.PutUint32(respBody[4:8], uint32(len(chunk)))
			copy(respBody[16:], chunk)
		default:
			status = ntStatusBadNetworkName
			respBody = encodeErrorResp()
		}

		hdr := make([]byte, smb2HeaderSize)
		copy(hdr[0:4], "\xfeSMB")
		binary.LittleEndian.PutUint16(hdr[4:6], smb2HeaderSize)
		binary.LittleEndian.PutUint32(hdr[8:12], status)
		binary.LittleEndian.PutUint16(hdr[12:14], cmd)
		binary.LittleEndian.PutUint16(hdr[14:16], 16) // credits granted
		binary.LittleEndian.PutUint32(hdr[16:20], smb2FlagServerToRedir)
		binary.LittleEndian.PutUint64(hdr[24:32], msgID)
		binary.LittleEndian.PutUint32(hdr[36:40], respTreeID)
		binary.LittleEndian.PutUint64(hdr[40:48], respSessID)

		total := len(hdr) + len(respBody)
		frame := make([]byte, 4+total)
		frame[1] = byte(total >> 16)
		frame[2] = byte(total >> 8)
		frame[3] = byte(total)
		copy(frame[4:], hdr)
		copy(frame[4+len(hdr):], respBody)
		if _, err := c.Write(frame); err != nil {
			return
		}
	}
}

func encodeErrorResp() []byte {
	b := make([]byte, 9)
	binary.LittleEndian.PutUint16(b[0:2], 9)
	return b
}

func encodeNegotiateResp() []byte {
	// Minimal SPNEGO negTokenInit advertising NTLMSSP OID 1.3.6.1.4.1.311.2.2.10.
	secBuf := []byte{
		0x60, 0x28, 0x06, 0x06, 0x2b, 0x06, 0x01, 0x05, 0x05, 0x02,
		0xa0, 0x1e, 0x30, 0x1c, 0xa0, 0x0e, 0x30, 0x0c, 0x06, 0x0a,
		0x2b, 0x06, 0x01, 0x04, 0x01, 0x82, 0x37, 0x02, 0x02, 0x0a,
		0xa3, 0x0a, 0x30, 0x08, 0xa0, 0x06, 0x0a, 0x01, 0x00, 0x04, 0x01, 0x00,
	}
	b := make([]byte, 64+len(secBuf))
	binary.LittleEndian.PutUint16(b[0:2], 65)
	binary.LittleEndian.PutUint16(b[2:4], 0x0001) // signing enabled (not required)
	binary.LittleEndian.PutUint16(b[4:6], 0x0202) // SMB 2.0.2
	binary.LittleEndian.PutUint32(b[28:32], 1<<20)
	binary.LittleEndian.PutUint32(b[32:36], 1<<20)
	binary.LittleEndian.PutUint32(b[36:40], 1<<20)
	binary.LittleEndian.PutUint16(b[56:58], uint16(smb2HeaderSize+64))
	binary.LittleEndian.PutUint16(b[58:60], uint16(len(secBuf)))
	copy(b[64:], secBuf)
	return b
}

func encodeSessionSetupChallenge() []byte {
	// Include a minimal TargetInfo AV_PAIR list (MsvAvEOL) for NTLMv2 clients.
	targetInfo := []byte{0x00, 0x00, 0x00, 0x00}
	ntlm := make([]byte, 56+len(targetInfo))
	copy(ntlm[0:8], "NTLMSSP\x00")
	binary.LittleEndian.PutUint32(ntlm[8:12], 2)         // Type 2 challenge
	binary.LittleEndian.PutUint32(ntlm[20:24], 0x628A8215) // negotiate flags
	copy(ntlm[24:32], []byte{1, 2, 3, 4, 5, 6, 7, 8})
	binary.LittleEndian.PutUint16(ntlm[40:42], uint16(len(targetInfo)))
	binary.LittleEndian.PutUint16(ntlm[42:44], uint16(len(targetInfo)))
	binary.LittleEndian.PutUint32(ntlm[44:48], 56)
	copy(ntlm[56:], targetInfo)
	secBuf := wrapSPNEGOChallenge(ntlm)
	b := make([]byte, 8+len(secBuf))
	binary.LittleEndian.PutUint16(b[0:2], 9)
	binary.LittleEndian.PutUint16(b[2:4], 0x0001) // guest flag
	binary.LittleEndian.PutUint16(b[4:6], uint16(smb2HeaderSize+8))
	binary.LittleEndian.PutUint16(b[6:8], uint16(len(secBuf)))
	copy(b[8:], secBuf)
	return b
}

func encodeSessionSetupAccept() []byte {
	// SPNEGO negTokenResp { negState: accept-completed (0) }
	secBuf := []byte{0xa1, 0x05, 0x30, 0x03, 0xa0, 0x01, 0x00}
	// Correct ASN.1 ENUMERATED tag 0x0a:
	secBuf = []byte{0xa1, 0x07, 0x30, 0x05, 0xa0, 0x03, 0x0a, 0x01, 0x00}
	b := make([]byte, 8+len(secBuf))
	binary.LittleEndian.PutUint16(b[0:2], 9)
	binary.LittleEndian.PutUint16(b[2:4], 0x0001) // guest flag
	binary.LittleEndian.PutUint16(b[4:6], uint16(smb2HeaderSize+8))
	binary.LittleEndian.PutUint16(b[6:8], uint16(len(secBuf)))
	copy(b[8:], secBuf)
	return b
}

func wrapSPNEGOChallenge(ntlm []byte) []byte {
	oid := []byte{0x06, 0x0a, 0x2b, 0x06, 0x01, 0x04, 0x01, 0x82, 0x37, 0x02, 0x02, 0x0a}
	supported := append([]byte{0xa1, byte(len(oid))}, oid...)
	negState := []byte{0xa0, 0x03, 0x0a, 0x01, 0x01} // accept-incomplete
	respTokInner := append([]byte{0x04, byte(len(ntlm))}, ntlm...)
	respTok := append([]byte{0xa2, byte(len(respTokInner))}, respTokInner...)
	var seq bytes.Buffer
	seq.Write(negState)
	seq.Write(supported)
	seq.Write(respTok)
	inner := append([]byte{0x30, byte(seq.Len())}, seq.Bytes()...)
	return append([]byte{0xa1, byte(len(inner))}, inner...)
}

func toFiletime(t time.Time) uint64 {
	if t.IsZero() {
		t = time.Unix(1700000000, 0)
	}
	return uint64(t.UnixNano()/100) + 116444736000000000
}

func fileAttrs(info os.FileInfo) uint32 {
	if info != nil && info.IsDir() {
		return smb2FileAttrDir
	}
	return smb2FileAttrNormal
}

func encodeCreateResp(fid uint64, info os.FileInfo) []byte {
	b := make([]byte, 88)
	binary.LittleEndian.PutUint16(b[0:2], 89)
	binary.LittleEndian.PutUint32(b[4:8], 1) // opened
	ft := toFiletime(info.ModTime())
	binary.LittleEndian.PutUint64(b[8:16], ft)
	binary.LittleEndian.PutUint64(b[16:24], ft)
	binary.LittleEndian.PutUint64(b[24:32], ft)
	binary.LittleEndian.PutUint64(b[32:40], ft)
	sz := uint64(info.Size())
	binary.LittleEndian.PutUint64(b[40:48], sz)
	binary.LittleEndian.PutUint64(b[48:56], sz)
	binary.LittleEndian.PutUint32(b[56:60], fileAttrs(info))
	binary.LittleEndian.PutUint64(b[64:72], fid)
	binary.LittleEndian.PutUint64(b[72:80], fid)
	return b
}

func encodeCloseResp(info os.FileInfo) []byte {
	b := make([]byte, 60)
	binary.LittleEndian.PutUint16(b[0:2], 60)
	if info != nil {
		ft := toFiletime(info.ModTime())
		binary.LittleEndian.PutUint64(b[8:16], ft)
		binary.LittleEndian.PutUint64(b[16:24], ft)
		binary.LittleEndian.PutUint64(b[24:32], ft)
		binary.LittleEndian.PutUint64(b[32:40], ft)
		sz := uint64(info.Size())
		binary.LittleEndian.PutUint64(b[40:48], sz)
		binary.LittleEndian.PutUint64(b[48:56], sz)
		binary.LittleEndian.PutUint32(b[56:60], fileAttrs(info))
	}
	return b
}

func encodeFileInfo(class byte, info os.FileInfo) []byte {
	ft := toFiletime(info.ModTime())
	sz := uint64(info.Size())
	attrs := fileAttrs(info)
	dirByte := byte(0)
	if info.IsDir() {
		dirByte = 1
	}
	switch class {
	case smb2FileBasicInfo:
		b := make([]byte, 40)
		binary.LittleEndian.PutUint64(b[0:8], ft)
		binary.LittleEndian.PutUint64(b[8:16], ft)
		binary.LittleEndian.PutUint64(b[16:24], ft)
		binary.LittleEndian.PutUint64(b[24:32], ft)
		binary.LittleEndian.PutUint32(b[32:36], attrs)
		return b
	case smb2FileStandardInfo:
		b := make([]byte, 24)
		binary.LittleEndian.PutUint64(b[0:8], sz)
		binary.LittleEndian.PutUint64(b[8:16], sz)
		binary.LittleEndian.PutUint32(b[16:20], 1)
		b[21] = dirByte
		return b
	case smb2FileInternalInfo:
		return make([]byte, 8)
	case smb2FileNetworkOpenIn:
		b := make([]byte, 56)
		binary.LittleEndian.PutUint64(b[0:8], ft)
		binary.LittleEndian.PutUint64(b[8:16], ft)
		binary.LittleEndian.PutUint64(b[16:24], ft)
		binary.LittleEndian.PutUint64(b[24:32], ft)
		binary.LittleEndian.PutUint64(b[32:40], sz)
		binary.LittleEndian.PutUint64(b[40:48], sz)
		binary.LittleEndian.PutUint32(b[48:52], attrs)
		return b
	case smb2FileAllInfo:
		b := make([]byte, 104)
		binary.LittleEndian.PutUint64(b[0:8], ft)
		binary.LittleEndian.PutUint64(b[8:16], ft)
		binary.LittleEndian.PutUint64(b[16:24], ft)
		binary.LittleEndian.PutUint64(b[24:32], ft)
		binary.LittleEndian.PutUint32(b[32:36], attrs)
		binary.LittleEndian.PutUint64(b[40:48], sz)
		binary.LittleEndian.PutUint64(b[48:56], sz)
		binary.LittleEndian.PutUint32(b[56:60], 1)
		b[61] = dirByte
		return b
	default:
		return make([]byte, 40)
	}
}

func encodeFSInfo(class byte) []byte {
	switch class {
	case smb2FileFsFullSizeInf:
		b := make([]byte, 32)
		binary.LittleEndian.PutUint64(b[0:8], 1024*1024) // total units
		binary.LittleEndian.PutUint64(b[8:16], 512*1024) // caller available
		binary.LittleEndian.PutUint64(b[16:24], 512*1024)
		binary.LittleEndian.PutUint32(b[24:28], 8)   // sectors per unit
		binary.LittleEndian.PutUint32(b[28:32], 512) // bytes per sector
		return b
	case smb2FileFsSizeInfo:
		b := make([]byte, 24)
		binary.LittleEndian.PutUint64(b[0:8], 1024*1024)
		binary.LittleEndian.PutUint64(b[8:16], 512*1024)
		binary.LittleEndian.PutUint32(b[16:20], 8)
		binary.LittleEndian.PutUint32(b[20:24], 512)
		return b
	default:
		return make([]byte, 24)
	}
}

func encodeDirEntries(entries []os.DirEntry) []byte {
	var out bytes.Buffer
	for i, e := range entries {
		info, err := e.Info()
		if err != nil {
			continue
		}
		nameBytes := encodeUTF16LE(e.Name())
		// FileDirectoryInformation fixed header is 64 bytes.
		entryLen := 64 + len(nameBytes)
		padded := (entryLen + 7) &^ 7
		buf := make([]byte, padded)
		if i < len(entries)-1 {
			binary.LittleEndian.PutUint32(buf[0:4], uint32(padded))
		}
		ft := toFiletime(info.ModTime())
		binary.LittleEndian.PutUint64(buf[8:16], ft)
		binary.LittleEndian.PutUint64(buf[16:24], ft)
		binary.LittleEndian.PutUint64(buf[24:32], ft)
		binary.LittleEndian.PutUint64(buf[32:40], ft)
		sz := uint64(info.Size())
		binary.LittleEndian.PutUint64(buf[40:48], sz)
		binary.LittleEndian.PutUint64(buf[48:56], sz)
		binary.LittleEndian.PutUint32(buf[56:60], fileAttrs(info))
		binary.LittleEndian.PutUint32(buf[60:64], uint32(len(nameBytes)))
		copy(buf[64:], nameBytes)
		out.Write(buf)
	}
	return out.Bytes()
}

func decodeUTF16LE(body []byte, offPos, lenPos int) string {
	if len(body) < lenPos+2 {
		return ""
	}
	absOff := int(binary.LittleEndian.Uint16(body[offPos : offPos+2]))
	nBytes := int(binary.LittleEndian.Uint16(body[lenPos : lenPos+2]))
	relOff := absOff - smb2HeaderSize
	if relOff < 0 || nBytes < 0 || relOff+nBytes > len(body) || nBytes%2 != 0 {
		return ""
	}
	raw := body[relOff : relOff+nBytes]
	u16 := make([]uint16, len(raw)/2)
	for i := range u16 {
		u16[i] = binary.LittleEndian.Uint16(raw[i*2 : i*2+2])
	}
	return string(utf16.Decode(u16))
}

func encodeUTF16LE(s string) []byte {
	u16 := utf16.Encode([]rune(s))
	b := make([]byte, len(u16)*2)
	for i, v := range u16 {
		binary.LittleEndian.PutUint16(b[i*2:i*2+2], v)
	}
	return b
}

var _ = errors.Is
