// Package sharemount serves an SMB share as a read-only local folder through
// FUSE, so the library scanner and game starts read network-share games
// folders as ordinary files. It needs /dev/fuse and calls mount(2) itself:
// no fusermount helper and no kernel SMB client.
package sharemount

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/hirochachacha/go-smb2"
)

// Share names one SMB share and the account that reads it. An empty Username
// is the guest account.
type Share struct {
	Server   string // host name or address, with an optional :port
	Name     string
	Username string
	Password string
	Domain   string
}

// tree is the remote side of a mount. Paths are slash separated and relative
// to the share; "" is the share itself.
type tree interface {
	Stat(ctx context.Context, path string) (fs.FileInfo, error)
	ReadDir(ctx context.Context, path string) ([]fs.FileInfo, error)
	Open(ctx context.Context, path string) (remoteFile, error)
	Close() error
}

type remoteFile interface {
	io.ReaderAt
	io.Closer
}

// ErrLogin means the server refused the account or the share.
var ErrLogin = errors.New("the server refused this account or share")

// smbTree keeps one SMB session open and opens a new one when the old one
// breaks, for example after the server restarts.
type smbTree struct {
	share Share
	mu    sync.Mutex
	conn  net.Conn
	sess  *smb2.Session
	mnt   *smb2.Share
	gen   int
}

func newSMBTree(share Share) *smbTree { return &smbTree{share: share} }

// opTimeout bounds one SMB call. go-smb2 has no per-call deadline for an
// open file, so a watchdog closes the connection of a call that hangs, which
// fails the call and makes the next one open a new session.
var opTimeout = 30 * time.Second

// maxCredits is how many credits a session asks the server for. A listing
// uses 16 (a 1 MiB answer) and a scan runs many at once; go-smb2 asks for 128.
const maxCredits = 512

// creditWait is the first pause before a call that ran short of credits is
// made again; the pause doubles up to creditWaitLimit.
var (
	creditWait      = 10 * time.Millisecond
	creditWaitLimit = time.Second
)

// shortOfCredits reports whether the server refused a call as malformed.
// go-smb2 sends a listing with the credits left at that moment, but still asks
// for the full answer, which a server refuses with STATUS_INVALID_PARAMETER.
// The same call goes through once others have given their credits back.
func shortOfCredits(err error) bool {
	const statusInvalidParameter = 0xC000000D
	var resp *smb2.ResponseError
	return errors.As(err, &resp) && resp.Code == statusInvalidParameter
}

func (t *smbTree) connect(ctx context.Context) (*smb2.Share, net.Conn, int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.mnt != nil {
		return t.mnt, t.conn, t.gen, nil
	}
	address := t.share.Server
	if _, _, err := net.SplitHostPort(address); err != nil {
		address = net.JoinHostPort(strings.Trim(address, "[]"), "445")
	}
	dctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(dctx, "tcp", address)
	if err != nil {
		return nil, nil, 0, err
	}
	stop := context.AfterFunc(dctx, func() { conn.Close() })
	user := t.share.Username
	if user == "" {
		user = "guest"
	}
	dialer := &smb2.Dialer{MaxCreditBalance: maxCredits, Initiator: &smb2.NTLMInitiator{User: user, Password: t.share.Password, Domain: t.share.Domain}}
	sess, err := dialer.DialContext(dctx, conn)
	if err != nil {
		stop()
		conn.Close()
		return nil, nil, 0, loginError(err)
	}
	mnt, err := sess.Mount(t.share.Name)
	if !stop() || err != nil {
		_ = sess.Logoff()
		conn.Close()
		if err != nil {
			return nil, nil, 0, loginError(err)
		}
		return nil, nil, 0, dctx.Err()
	}
	t.conn, t.sess, t.mnt = conn, sess, mnt
	t.gen++
	return mnt, conn, t.gen, nil
}

// loginError tells a server that refused the account or share from one that
// went away before it answered.
func loginError(err error) error {
	var broke *smb2.TransportError
	var network net.Error
	if errors.As(err, &broke) || errors.As(err, &network) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, net.ErrClosed) {
		return err
	}
	return ErrLogin
}

// drop forgets the session of generation gen, if it is still the current one.
func (t *smbTree) drop(gen int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.mnt == nil || t.gen != gen {
		return
	}
	t.conn.Close()
	t.conn, t.sess, t.mnt = nil, nil, nil
}

// do runs op on the current session and once more on a fresh one when the
// first failure was not an answer from the server about the file. Files that
// op opens outlive ctx, so the share op gets is not bound to it.
func (t *smbTree) do(ctx context.Context, op func(*smb2.Share, net.Conn) error) error {
	var err error
	for attempt := 0; attempt < 2; attempt++ {
		mnt, conn, gen, cerr := t.connect(ctx)
		if cerr != nil {
			return cerr
		}
		for wait := creditWait; ; wait *= 2 {
			watchdog := time.AfterFunc(opTimeout, func() { conn.Close() })
			err = op(mnt, conn)
			watchdog.Stop()
			if !shortOfCredits(err) || wait > creditWaitLimit || ctx.Err() != nil {
				break
			}
			time.Sleep(wait)
		}
		if err == nil || answered(err) {
			return err
		}
		t.drop(gen)
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	return err
}

// answered reports whether err is the server's answer about a path, which
// another session would give again.
func answered(err error) bool {
	var resp *smb2.ResponseError
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) || errors.As(err, &resp)
}

func smbPath(p string) string { return strings.ReplaceAll(p, "/", `\`) }

func (t *smbTree) Stat(ctx context.Context, p string) (info fs.FileInfo, err error) {
	err = t.do(ctx, func(s *smb2.Share, _ net.Conn) error {
		info, err = s.Stat(smbPath(p))
		return err
	})
	return info, err
}

func (t *smbTree) ReadDir(ctx context.Context, p string) (infos []fs.FileInfo, err error) {
	err = t.do(ctx, func(s *smb2.Share, _ net.Conn) error {
		infos, err = s.ReadDir(smbPath(p))
		return err
	})
	return infos, err
}

func (t *smbTree) Open(ctx context.Context, p string) (remoteFile, error) {
	f := &smbFile{tree: t, path: p}
	if err := f.reopen(ctx); err != nil {
		return nil, err
	}
	return f, nil
}

func (t *smbTree) Close() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.mnt != nil {
		t.conn.SetDeadline(time.Now().Add(time.Second))
		_ = t.mnt.Umount()
		_ = t.sess.Logoff()
		t.conn.Close()
		t.conn, t.sess, t.mnt = nil, nil, nil
	}
	return nil
}

// smbFile reopens itself on a new session when its session breaks.
type smbFile struct {
	tree *smbTree
	path string
	mu   sync.Mutex
	file *smb2.File
	conn net.Conn
}

func (f *smbFile) reopen(ctx context.Context) error {
	return f.tree.do(ctx, func(s *smb2.Share, conn net.Conn) error {
		file, err := s.Open(smbPath(f.path))
		if err == nil {
			f.file, f.conn = file, conn
		}
		return err
	})
}

func (f *smbFile) readAt(p []byte, off int64) (int, error) {
	conn := f.conn
	watchdog := time.AfterFunc(opTimeout, func() { conn.Close() })
	defer watchdog.Stop()
	return f.file.ReadAt(p, off)
}

func (f *smbFile) ReadAt(p []byte, off int64) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.file == nil {
		if err := f.reopen(context.Background()); err != nil {
			return 0, err
		}
	}
	n, err := f.readAt(p, off)
	if err == nil || err == io.EOF || answered(err) {
		return n, err
	}
	// The session broke under this handle: read again on a new one.
	f.file = nil
	f.tree.dropConn(f.conn)
	if err := f.reopen(context.Background()); err != nil {
		return 0, err
	}
	return f.readAt(p, off)
}

func (f *smbFile) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.file == nil {
		return nil
	}
	// Bounded like every other call, so a silent server can't hold the
	// FUSE release.
	conn := f.conn
	watchdog := time.AfterFunc(opTimeout, func() { conn.Close() })
	defer watchdog.Stop()
	err := f.file.Close()
	f.file = nil
	return err
}

// dropConn forgets the current session if it still uses conn.
func (t *smbTree) dropConn(conn net.Conn) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.mnt != nil && t.conn == conn {
		t.conn.Close()
		t.conn, t.sess, t.mnt = nil, nil, nil
	}
}
