// SPDX-License-Identifier: GPL-3.0-or-later

package sshd

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/netip"
	"os"
	"path"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/fes-system/fes/platform/embedded/fesos/network"
	"github.com/fes-system/fes/platform/embedded/fesos/psci"
	"github.com/fes-system/fes/platform/embedded/fesos/serial"
	"github.com/fes-system/fes/platform/embedded/fesos/shell"
)

type memNode struct {
	isDir   bool
	data    []byte
	modTime time.Time
}

type memFS struct {
	mu       sync.Mutex
	writable bool
	nodes    map[string]*memNode
}

func newMemFS(writable bool) *memFS {
	return &memFS{
		writable: writable,
		nodes: map[string]*memNode{
			".": {isDir: true, modTime: time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)},
		},
	}
}

func (m *memFS) Writable() bool { return m.writable }

func (m *memFS) Open(name string) (fs.File, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	n, ok := m.nodes[name]
	if !ok {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	return &memFile{name: name, isDir: n.isDir, modTime: n.modTime, data: append([]byte(nil), n.data...)}, nil
}

func (m *memFS) Stat(name string) (fs.FileInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n, ok := m.nodes[name]
	if !ok {
		return nil, &fs.PathError{Op: "stat", Path: name, Err: fs.ErrNotExist}
	}
	return synthInfo{name: path.Base(name), isDir: n.isDir, size: int64(len(n.data)), modTime: n.modTime}, nil
}

func (m *memFS) ReadDir(name string) ([]fs.DirEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n, ok := m.nodes[name]
	if !ok {
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: fs.ErrNotExist}
	}
	if !n.isDir {
		return nil, fs.ErrInvalid
	}
	var out []fs.DirEntry
	for k, v := range m.nodes {
		if k == "." || k == name {
			continue
		}
		if name == "." && !strings.Contains(k, "/") {
			out = append(out, fs.FileInfoToDirEntry(synthInfo{name: k, isDir: v.isDir, size: int64(len(v.data)), modTime: v.modTime}))
		} else if name != "." && path.Dir(k) == name {
			out = append(out, fs.FileInfoToDirEntry(synthInfo{name: path.Base(k), isDir: v.isDir, size: int64(len(v.data)), modTime: v.modTime}))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name() < out[j].Name() })
	return out, nil
}

func (m *memFS) ReadFile(name string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n, ok := m.nodes[name]
	if !ok {
		return nil, &fs.PathError{Op: "readfile", Path: name, Err: fs.ErrNotExist}
	}
	if n.isDir {
		return nil, fs.ErrInvalid
	}
	return append([]byte(nil), n.data...), nil
}

func (m *memFS) ReplaceFile(_ context.Context, name string, data []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.writable {
		return shell.ErrReadOnly
	}
	if p := path.Dir(name); p != "." {
		pn, ok := m.nodes[p]
		if !ok || !pn.isDir {
			return &fs.PathError{Op: "write", Path: name, Err: fs.ErrNotExist}
		}
	}
	m.nodes[name] = &memNode{data: append([]byte(nil), data...), modTime: time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)}
	return nil
}

func (m *memFS) RemoveFile(_ context.Context, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.writable {
		return shell.ErrReadOnly
	}
	n, ok := m.nodes[name]
	if !ok {
		return fs.ErrNotExist
	}
	if n.isDir {
		return errors.New("is a directory")
	}
	delete(m.nodes, name)
	return nil
}

func (m *memFS) MkdirAll(_ context.Context, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.writable {
		return shell.ErrReadOnly
	}
	cur := ""
	for _, p := range strings.Split(name, "/") {
		if cur == "" {
			cur = p
		} else {
			cur += "/" + p
		}
		if _, ok := m.nodes[cur]; !ok {
			m.nodes[cur] = &memNode{isDir: true, modTime: time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)}
		}
	}
	return nil
}

func (m *memFS) RemoveDir(_ context.Context, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.writable {
		return shell.ErrReadOnly
	}
	n, ok := m.nodes[name]
	if !ok || !n.isDir {
		return fs.ErrNotExist
	}
	for k := range m.nodes {
		if strings.HasPrefix(k, name+"/") {
			return errors.New("directory not empty")
		}
	}
	delete(m.nodes, name)
	return nil
}

func (m *memFS) Rename(_ context.Context, oldName, newName string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.writable {
		return shell.ErrReadOnly
	}
	n, ok := m.nodes[oldName]
	if !ok {
		return fs.ErrNotExist
	}
	delete(m.nodes, oldName)
	m.nodes[newName] = n
	return nil
}

func (m *memFS) Flush() error { return nil }

func (m *memFS) StatFS(_ context.Context) ([]shell.StatFSInfo, error) {
	return []shell.StatFSInfo{{Mount: "/", FSType: "memfs", Label: "SSH", TotalBytes: 32 << 20, UsedBytes: 1 << 20, FreeBytes: 31 << 20, Writable: m.writable}}, nil
}

type memFile struct {
	name    string
	isDir   bool
	data    []byte
	modTime time.Time
	off     int
}

func (f *memFile) Stat() (fs.FileInfo, error) {
	return synthInfo{name: path.Base(f.name), isDir: f.isDir, size: int64(len(f.data)), modTime: f.modTime}, nil
}

func (f *memFile) Read(p []byte) (int, error) {
	if f.off >= len(f.data) {
		return 0, io.EOF
	}
	n := copy(p, f.data[f.off:])
	f.off += n
	return n, nil
}

func (f *memFile) ReadAt(p []byte, off int64) (int, error) {
	if off >= int64(len(f.data)) {
		return 0, io.EOF
	}
	n := copy(p, f.data[off:])
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

func (f *memFile) Close() error { return nil }

type hostEndpoint struct {
	addr net.Addr
}

func (e *hostEndpoint) ListenTCP(_ context.Context, _ uint16) (net.Listener, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	e.addr = ln.Addr()
	return ln, nil
}

func testClientKey(t *testing.T) (ssh.Signer, string) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return signer, string(ssh.MarshalAuthorizedKey(sshPub))
}

func TestParseProvisioning(t *testing.T) {
	_, pubStr := testClientKey(t)
	valid := fmt.Sprintf(`{"port":2222,"username":"player","password":"secret-value","authorized_keys":[%q]}`, strings.TrimSpace(pubStr))
	cfg, err := ParseProvisioning([]byte(valid))
	if err != nil {
		t.Fatalf("ParseProvisioning valid: %v", err)
	}
	if cfg.Port != 2222 || cfg.Username != "player" || cfg.Password != "secret-value" || len(cfg.AuthorizedKeys) != 1 {
		t.Fatalf("unexpected provisioning: %+v", cfg)
	}

	// Default port and username
	def, err := ParseProvisioning([]byte(`{"password":"pw"}`))
	if err != nil {
		t.Fatalf("ParseProvisioning defaults: %v", err)
	}
	if def.Port != DefaultPort || def.Username != DefaultUsername {
		t.Fatalf("unexpected defaults: %+v", def)
	}

	// Missing auth fails closed
	if _, err := ParseProvisioning([]byte(`{"port":22}`)); !errors.Is(err, ErrNoAuthConfigured) {
		t.Fatalf("expected ErrNoAuthConfigured, got %v", err)
	}

	// Value-free errors (never leak password fragment)
	badCases := []string{
		`{"password": 12345}`,
		`{"password":"leaked-secret-token","unknown":true}`,
		`{"password":"leaked-secret-token","password":"dup"}`,
		`{"password":"leaked-secret-token","authorized_keys":["not-a-key"]}`,
		`{"password":"leaked-secret-token"} trailing`,
		`not-json`,
	}
	for _, raw := range badCases {
		_, err := ParseProvisioning([]byte(raw))
		if err == nil {
			t.Fatalf("expected error for %q", raw)
		}
		if strings.Contains(err.Error(), "leaked-secret-token") {
			t.Fatalf("error leaked secret: %v", err)
		}
	}
}

func TestEntropyRequirement(t *testing.T) {
	if _, err := NewServer(Config{
		Password:      "pw",
		EntropySource: func() psci.EntropySource { return psci.EntropyCounterFallback },
	}); !errors.Is(err, ErrHardwareEntropyRequired) {
		t.Fatalf("expected ErrHardwareEntropyRequired, got %v", err)
	}

	if _, err := NewServer(Config{
		Password:             "pw",
		EntropySource:        func() psci.EntropySource { return psci.EntropyCounterFallback },
		AllowFallbackEntropy: true,
	}); err != nil {
		t.Fatalf("expected fallback allowed when opted in, got %v", err)
	}

	if _, err := NewServer(Config{
		Password:      "pw",
		EntropySource: func() psci.EntropySource { return psci.EntropySMCCCTRNG64 },
	}); err != nil {
		t.Fatalf("expected hardware RNG accepted, got %v", err)
	}
}

func sftpCall(t *testing.T, rw io.ReadWriter, pktType byte, payload []byte) (byte, []byte) {
	t.Helper()
	var hdr [5]byte
	binary.BigEndian.PutUint32(hdr[:4], uint32(1+len(payload)))
	hdr[4] = pktType
	if _, err := rw.Write(hdr[:]); err != nil {
		t.Fatalf("sftp write hdr: %v", err)
	}
	if len(payload) > 0 {
		if _, err := rw.Write(payload); err != nil {
			t.Fatalf("sftp write body: %v", err)
		}
	}
	var respHdr [5]byte
	if _, err := io.ReadFull(rw, respHdr[:]); err != nil {
		t.Fatalf("sftp read hdr: %v", err)
	}
	n := binary.BigEndian.Uint32(respHdr[:4])
	if n < 1 {
		t.Fatalf("sftp short resp: %d", n)
	}
	body := make([]byte, n-1)
	if len(body) > 0 {
		if _, err := io.ReadFull(rw, body); err != nil {
			t.Fatalf("sftp read body: %v", err)
		}
	}
	return respHdr[4], body
}

func sftpExpectStatus(t *testing.T, rw io.ReadWriter, pktType byte, payload []byte, wantCode uint32) {
	t.Helper()
	rt, body := sftpCall(t, rw, pktType, payload)
	if rt != sshFXPStatus {
		t.Fatalf("expected status packet, got type %d", rt)
	}
	_, rest, ok := readUint32(body)
	if !ok {
		t.Fatal("truncated status reqID")
	}
	code, _, ok := readUint32(rest)
	if !ok {
		t.Fatal("truncated status code")
	}
	if code != wantCode {
		t.Fatalf("sftp status = %d, want %d (body=%q)", code, wantCode, body)
	}
}

func exerciseSFTPRoundTrip(t *testing.T, client *ssh.Client, writable bool) {
	t.Helper()
	sess, err := client.NewSession()
	if err != nil {
		t.Fatalf("NewSession sftp: %v", err)
	}
	defer sess.Close()
	stdin, err := sess.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := sess.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := sess.RequestSubsystem("sftp"); err != nil {
		t.Fatalf("RequestSubsystem sftp: %v", err)
	}
	rw := struct {
		io.Reader
		io.Writer
	}{stdout, stdin}

	// INIT
	var initBuf bytes.Buffer
	appendUint32(&initBuf, sftpVersion)
	rt, body := sftpCall(t, rw, sshFXPInit, initBuf.Bytes())
	if rt != sshFXPVersion {
		t.Fatalf("expected VERSION, got %d", rt)
	}
	ver, _, _ := readUint32(body)
	if ver != sftpVersion {
		t.Fatalf("sftp version = %d, want %d", ver, sftpVersion)
	}

	// REALPATH
	var rp bytes.Buffer
	appendUint32(&rp, 1)
	appendString(&rp, ".")
	rt, _ = sftpCall(t, rw, sshFXPRealpath, rp.Bytes())
	if rt != sshFXPName {
		t.Fatalf("REALPATH got type %d", rt)
	}

	if !writable {
		var mk bytes.Buffer
		appendUint32(&mk, 2)
		appendString(&mk, "/nope")
		appendUint32(&mk, 0)
		sftpExpectStatus(t, rw, sshFXPMkdir, mk.Bytes(), sshFXPermissionDenied)
		_ = stdin.Close()
		return
	}

	// MKDIR /sftpdir
	var mk bytes.Buffer
	appendUint32(&mk, 2)
	appendString(&mk, "/sftpdir")
	appendUint32(&mk, 0)
	sftpExpectStatus(t, rw, sshFXPMkdir, mk.Bytes(), sshFXOk)

	// OPEN for write
	var op bytes.Buffer
	appendUint32(&op, 3)
	appendString(&op, "/sftpdir/test.bin")
	appendUint32(&op, sshFXFWrite|sshFXFCreat|sshFXFTrunc)
	appendUint32(&op, 0)
	rt, body = sftpCall(t, rw, sshFXPOpen, op.Bytes())
	if rt != sshFXPHandle {
		t.Fatalf("OPEN write got type %d", rt)
	}
	_, rest, _ := readUint32(body)
	handle, _, _ := readString(rest)

	// WRITE
	payload := []byte("sftp-roundtrip-payload-1234567890")
	var wr bytes.Buffer
	appendUint32(&wr, 4)
	appendString(&wr, handle)
	var off [8]byte
	binary.BigEndian.PutUint64(off[:], 0)
	wr.Write(off[:])
	appendString(&wr, string(payload))
	sftpExpectStatus(t, rw, sshFXPWrite, wr.Bytes(), sshFXOk)

	// CLOSE commits file
	var cl bytes.Buffer
	appendUint32(&cl, 5)
	appendString(&cl, handle)
	sftpExpectStatus(t, rw, sshFXPClose, cl.Bytes(), sshFXOk)

	// STAT
	var st bytes.Buffer
	appendUint32(&st, 6)
	appendString(&st, "/sftpdir/test.bin")
	rt, _ = sftpCall(t, rw, sshFXPStat, st.Bytes())
	if rt != sshFXPAttrs {
		t.Fatalf("STAT got type %d", rt)
	}

	// RENAME
	var rn bytes.Buffer
	appendUint32(&rn, 7)
	appendString(&rn, "/sftpdir/test.bin")
	appendString(&rn, "/sftpdir/renamed.bin")
	sftpExpectStatus(t, rw, sshFXPRename, rn.Bytes(), sshFXOk)

	// OPENDIR + READDIR
	var od bytes.Buffer
	appendUint32(&od, 8)
	appendString(&od, "/sftpdir")
	rt, body = sftpCall(t, rw, sshFXPOpendir, od.Bytes())
	if rt != sshFXPHandle {
		t.Fatalf("OPENDIR got type %d", rt)
	}
	_, rest, _ = readUint32(body)
	dHandle, _, _ := readString(rest)

	var rd bytes.Buffer
	appendUint32(&rd, 9)
	appendString(&rd, dHandle)
	rt, body = sftpCall(t, rw, sshFXPReaddir, rd.Bytes())
	if rt != sshFXPName || !bytes.Contains(body, []byte("renamed.bin")) {
		t.Fatalf("READDIR unexpected: type=%d body=%q", rt, body)
	}
	sftpExpectStatus(t, rw, sshFXPReaddir, rd.Bytes(), sshFXEOF)

	var cd bytes.Buffer
	appendUint32(&cd, 10)
	appendString(&cd, dHandle)
	sftpExpectStatus(t, rw, sshFXPClose, cd.Bytes(), sshFXOk)

	// OPEN read + READ + EOF
	var or bytes.Buffer
	appendUint32(&or, 11)
	appendString(&or, "/sftpdir/renamed.bin")
	appendUint32(&or, sshFXFRead)
	appendUint32(&or, 0)
	rt, body = sftpCall(t, rw, sshFXPOpen, or.Bytes())
	if rt != sshFXPHandle {
		t.Fatalf("OPEN read got type %d", rt)
	}
	_, rest, _ = readUint32(body)
	rHandle, _, _ := readString(rest)

	var rr bytes.Buffer
	appendUint32(&rr, 12)
	appendString(&rr, rHandle)
	rr.Write(off[:])
	appendUint32(&rr, 4096)
	rt, body = sftpCall(t, rw, sshFXPRead, rr.Bytes())
	if rt != sshFXPData {
		t.Fatalf("READ got type %d", rt)
	}
	_, rest, _ = readUint32(body)
	gotData, _, _ := readBytes(rest)
	if !bytes.Equal(gotData, payload) {
		t.Fatalf("SFTP read mismatch: got %q want %q", gotData, payload)
	}
	var cr bytes.Buffer
	appendUint32(&cr, 13)
	appendString(&cr, rHandle)
	sftpExpectStatus(t, rw, sshFXPClose, cr.Bytes(), sshFXOk)

	// REMOVE + RMDIR
	var rm bytes.Buffer
	appendUint32(&rm, 14)
	appendString(&rm, "/sftpdir/renamed.bin")
	sftpExpectStatus(t, rw, sshFXPRemove, rm.Bytes(), sshFXOk)

	var rmd bytes.Buffer
	appendUint32(&rmd, 15)
	appendString(&rmd, "/sftpdir")
	sftpExpectStatus(t, rw, sshFXPRmdir, rmd.Bytes(), sshFXOk)

	_ = stdin.Close()
	if n, err := io.Copy(io.Discard, stdout); err != nil || n != 0 {
		t.Fatalf("sftp stdout drain: n=%d err=%v", n, err)
	}
}

func TestSSHDExecShellSFTPPersistence(t *testing.T) {
	m := newMemFS(true)
	_ = m.MkdirAll(context.Background(), "FES")
	var logRing serial.LogRing
	logRing.Append([]byte("FES_BOOT_OK\n"))
	clientSigner, pubStr := testClientKey(t)

	cfg := Config{
		Username:       "fes",
		Password:       "console-pw",
		AuthorizedKeys: []string{pubStr},
		FailureDelay:   10 * time.Millisecond,
		EntropySource:  func() psci.EntropySource { return psci.EntropySMCCCTRNG64 },
		Shell: shell.Config{
			FS:       m,
			Hostname: "de25-test",
			Tools: shell.Tools{
				ConsoleLog: &logRing,
			},
		},
	}

	srv, err := NewServer(cfg)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	ep := &hostEndpoint{}
	if err := srv.Start(context.Background(), ep); err != nil {
		t.Fatalf("Start: %v", err)
	}
	addr := srv.Addr()
	fp1 := srv.HostKeyFingerprint()

	// Wrong password rejected
	if _, err := ssh.Dial("tcp", addr, &ssh.ClientConfig{
		User:            "fes",
		Auth:            []ssh.AuthMethod{ssh.Password("wrong")},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
	}); err == nil {
		t.Fatal("expected wrong password to fail")
	}

	// Password auth works
	pwClient, err := ssh.Dial("tcp", addr, &ssh.ClientConfig{
		User:            "fes",
		Auth:            []ssh.AuthMethod{ssh.Password("console-pw")},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
	})
	if err != nil {
		t.Fatalf("Dial password: %v", err)
	}
	defer pwClient.Close()

	// exec write + cat + dmesg + unknown exit code
	s1, err := pwClient.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	s1.Stdin = strings.NewReader("via-ssh-write")
	if err := s1.Run("write /FES/MSG.TXT"); err != nil {
		t.Fatalf("exec write: %v", err)
	}
	s1.Close()

	s2, err := pwClient.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	out, err := s2.Output("cat /FES/MSG.TXT")
	s2.Close()
	if err != nil || string(out) != "via-ssh-write" {
		t.Fatalf("exec cat: %q err=%v", out, err)
	}

	s3, err := pwClient.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	dmesgOut, err := s3.Output("dmesg")
	s3.Close()
	if err != nil || !strings.Contains(string(dmesgOut), "FES_BOOT_OK") {
		t.Fatalf("exec dmesg: %q err=%v", dmesgOut, err)
	}

	s4, err := pwClient.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	if err := s4.Run("no_such_cmd"); err == nil {
		t.Fatal("expected non-zero exit code for unknown command")
	}
	s4.Close()

	// Interactive PTY shell
	ps, err := pwClient.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	if err := ps.RequestPty("xterm", 24, 80, ssh.TerminalModes{}); err != nil {
		t.Fatalf("RequestPty: %v", err)
	}
	var ptyOut bytes.Buffer
	ps.Stdin = strings.NewReader("cd /FES\rpwd\rexit\r")
	ps.Stdout = &ptyOut
	if err := ps.Shell(); err != nil {
		t.Fatalf("Shell: %v", err)
	}
	if err := ps.Wait(); err != nil {
		t.Fatalf("Shell Wait: %v", err)
	}
	if !strings.Contains(ptyOut.String(), "/FES") {
		t.Fatalf("unexpected PTY output: %q", ptyOut.String())
	}

	// Pubkey auth + SFTP round trip
	pkClient, err := ssh.Dial("tcp", addr, &ssh.ClientConfig{
		User:            "fes",
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(clientSigner)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
	})
	if err != nil {
		t.Fatalf("Dial pubkey: %v", err)
	}
	exerciseSFTPRoundTrip(t, pkClient, true)
	pkClient.Close()
	pwClient.Close()

	stopCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := srv.Stop(stopCtx); err != nil {
		t.Fatalf("Stop: %v", err)
	}

	// Restart verifies persisted host key fingerprint matches
	srv2, err := NewServer(cfg)
	if err != nil {
		t.Fatalf("NewServer restart: %v", err)
	}
	if srv2.HostKeyFingerprint() != fp1 {
		t.Fatalf("host key did not persist: got %s want %s", srv2.HostKeyFingerprint(), fp1)
	}
}

type wireLinkDev struct {
	in  <-chan []byte
	out chan<- []byte
}

func (d wireLinkDev) Receive(buf []byte) (int, error) {
	select {
	case f := <-d.in:
		return copy(buf, f), nil
	default:
		return 0, nil
	}
}
func (d wireLinkDev) Transmit(frame []byte) error {
	select {
	case d.out <- append([]byte(nil), frame...):
		return nil
	default:
		return errors.New("tx ring full")
	}
}

func TestSSHDOverLnetoLink(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	sToC := make(chan []byte, 256)
	cToS := make(chan []byte, 256)
	linkSrv, err := network.NewLink(nil, wireLinkDev{in: cToS, out: sToC}, "192.0.2.10/24", "02:aa:00:00:02:01", "")
	if err != nil {
		t.Fatalf("NewLink srv: %v", err)
	}
	linkCli, err := network.NewLink(nil, wireLinkDev{in: sToC, out: cToS}, "192.0.2.20/24", "02:aa:00:00:02:02", "")
	if err != nil {
		t.Fatalf("NewLink cli: %v", err)
	}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); _ = linkSrv.Start(ctx) }()
	go func() { defer wg.Done(); _ = linkCli.Start(ctx) }()
	defer func() { cancel(); wg.Wait() }()

	m := newMemFS(true)
	srv, err := NewServer(Config{
		Port:                 2222,
		Username:             "fes",
		Password:             "lneto-pw",
		AllowFallbackEntropy: true,
		FailureDelay:         10 * time.Millisecond,
		Shell:                shell.Config{FS: m, Hostname: "lneto"},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	if err := srv.Start(ctx, linkSrv); err != nil {
		t.Fatalf("Start on lneto: %v", err)
	}
	defer func() {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer stopCancel()
		_ = srv.Stop(stopCtx)
	}()

	conn, err := linkCli.DialTCP(ctx, netip.MustParseAddrPort("192.0.2.10:2222"))
	if err != nil {
		t.Fatalf("DialTCP over lneto: %v", err)
	}
	sshConn, chans, reqs, err := ssh.NewClientConn(conn, "192.0.2.10:2222", &ssh.ClientConfig{
		User:            "fes",
		Auth:            []ssh.AuthMethod{ssh.Password("lneto-pw")},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
	})
	if err != nil {
		t.Fatalf("ssh.NewClientConn over lneto: %v", err)
	}
	cli := ssh.NewClient(sshConn, chans, reqs)
	defer cli.Close()

	sess, err := cli.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	out, err := sess.Output("uname")
	sess.Close()
	if err != nil || !strings.Contains(string(out), "lneto") {
		t.Fatalf("uname over lneto: %q err=%v", out, err)
	}

	exerciseSFTPRoundTrip(t, cli, true)

	// Stopping the server hangs up on a client that is logged in and idle. A
	// closed listener sends nothing more, not even for its open connections.
	hungUp := make(chan struct{})
	go func() { defer close(hungUp); _ = sshConn.Wait() }()
	stopCtx, stopCancel := context.WithTimeout(ctx, 2*time.Second)
	defer stopCancel()
	if err := srv.Stop(stopCtx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	select {
	case <-hungUp:
	case <-time.After(2 * time.Second):
		t.Fatal("the client still holds its session after the server stopped")
	}
}

func TestSSHDReadOnlySFTPRefusal(t *testing.T) {
	ro := newMemFS(false)
	srv, err := NewServer(Config{
		Username:             "fes",
		Password:             "ro-pw",
		AllowFallbackEntropy: true,
		Shell:                shell.Config{FS: ro},
	})
	if err != nil {
		t.Fatal(err)
	}
	ep := &hostEndpoint{}
	if err := srv.Start(context.Background(), ep); err != nil {
		t.Fatal(err)
	}
	defer srv.Stop(context.Background())

	cli, err := ssh.Dial("tcp", srv.Addr(), &ssh.ClientConfig{
		User:            "fes",
		Auth:            []ssh.AuthMethod{ssh.Password("ro-pw")},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	exerciseSFTPRoundTrip(t, cli, false)
}

// TestLiveSSH exercises a running SSH server (used by run_suites.py against live QEMU).
func TestLiveSSH(t *testing.T) {
	addr := os.Getenv("FES_LIVE_SSH_ADDR")
	if addr == "" {
		t.Skip("FES_LIVE_SSH_ADDR not set")
	}
	user := os.Getenv("FES_LIVE_SSH_USER")
	pass := os.Getenv("FES_LIVE_SSH_PASS")
	cli, err := ssh.Dial("tcp", addr, &ssh.ClientConfig{
		User:            user,
		Auth:            []ssh.AuthMethod{ssh.Password(pass)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         15 * time.Second,
	})
	if err != nil {
		t.Fatalf("live SSH dial %s: %v", addr, err)
	}
	defer cli.Close()

	for _, cmd := range []string{"uname", "ls /FES", "df", "status", "dmesg -n 5"} {
		sess, err := cli.NewSession()
		if err != nil {
			t.Fatalf("NewSession(%q): %v", cmd, err)
		}
		out, err := sess.Output(cmd)
		sess.Close()
		if err != nil {
			t.Fatalf("exec %q failed: %v out=%q", cmd, err, out)
		}
		t.Logf("%s => %s", cmd, strings.TrimSpace(string(out)))
	}

	// Write + read back via exec
	ws, err := cli.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	ws.Stdin = strings.NewReader("qemu-ssh-ok")
	if out, err := ws.CombinedOutput("write /FES/SSH_CHECK.TXT"); err != nil {
		t.Fatalf("live write: %v out=%q", err, out)
	}
	ws.Close()

	rs, err := cli.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	got, err := rs.Output("cat /FES/SSH_CHECK.TXT")
	rs.Close()
	if err != nil || string(got) != "qemu-ssh-ok" {
		t.Fatalf("live cat: %q err=%v", got, err)
	}

	exerciseSFTPRoundTrip(t, cli, true)
}

func TestEncodeProvisioningRoundTrip(t *testing.T) {
	in := Provisioning{Port: 2222, Username: "admin", Password: "secret"}
	raw, err := EncodeProvisioning(in)
	if err != nil {
		t.Fatalf("EncodeProvisioning: %v", err)
	}
	got, err := ParseProvisioning(raw)
	if err != nil {
		t.Fatalf("ParseProvisioning: %v", err)
	}
	if got.Port != in.Port || got.Username != in.Username || got.Password != in.Password {
		t.Fatalf("round-trip mismatch: got=%+v want=%+v", got, in)
	}
	if _, err := EncodeProvisioning(Provisioning{Username: "admin"}); !errors.Is(err, ErrNoAuthConfigured) {
		t.Fatalf("expected ErrNoAuthConfigured, got %v", err)
	}
}
