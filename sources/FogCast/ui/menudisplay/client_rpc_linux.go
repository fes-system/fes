//go:build linux

package menudisplay

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

func (c *Client) dial(ctx context.Context) (*net.UnixConn, error) {
	if c == nil || c.Path == "" {
		return nil, errors.New("menu runtime socket unavailable")
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", c.Path)
	if err != nil {
		return nil, err
	}
	u, ok := conn.(*net.UnixConn)
	if !ok {
		conn.Close()
		return nil, errors.New("menu runtime is not a Unix socket")
	}
	deadline := time.Now().Add(4 * time.Second)
	if user, ok := ctx.Deadline(); ok && user.Before(deadline) {
		deadline = user
	}
	if err := u.SetDeadline(deadline); err != nil {
		u.Close()
		return nil, err
	}
	return u, nil
}

func send(conn *net.UnixConn, message any, fd int) error {
	data, err := json.Marshal(message)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	var rights []byte
	if fd >= 0 {
		rights = unix.UnixRights(fd)
	}
	n, _, err := conn.WriteMsgUnix(data, rights, nil)
	if err != nil {
		return err
	}
	if n != len(data) {
		return errors.New("short menu request")
	}
	return nil
}

func receive(conn *net.UnixConn) (reply, []int, error) {
	var line []byte
	var fds []int
	bad := func(err error) (reply, []int, error) {
		for _, fd := range fds {
			unix.Close(fd)
		}
		return reply{}, nil, err
	}
	for {
		var buf [4096]byte
		var oob [128]byte
		n, oobn, flags, _, err := conn.ReadMsgUnix(buf[:], oob[:])
		if err != nil {
			return bad(err)
		}
		if n == 0 {
			return bad(errors.New("menu response ended before newline"))
		}
		if flags&(unix.MSG_TRUNC|unix.MSG_CTRUNC) != 0 {
			return bad(errors.New("truncated menu response"))
		}
		if oobn > 0 {
			messages, err := unix.ParseSocketControlMessage(oob[:oobn])
			if err != nil {
				return bad(err)
			}
			for _, control := range messages {
				if control.Header.Level != unix.SOL_SOCKET || control.Header.Type != unix.SCM_RIGHTS {
					return bad(errors.New("invalid menu descriptor"))
				}
				got, err := unix.ParseUnixRights(&control)
				if err != nil {
					return bad(err)
				}
				for _, fd := range got {
					unix.CloseOnExec(fd)
				}
				fds = append(fds, got...)
			}
			if len(fds) > 1 {
				return bad(errors.New("too many menu descriptors"))
			}
		}
		line = append(line, buf[:n]...)
		if len(line) > maxReply {
			return bad(errors.New("menu response too large"))
		}
		if end := bytes.IndexByte(line, '\n'); end >= 0 {
			if end != len(line)-1 {
				return bad(errors.New("extra menu response bytes"))
			}
			var result reply
			if err := json.Unmarshal(line[:end], &result); err != nil {
				return bad(err)
			}
			if !result.OK {
				if result.Error == nil {
					return bad(errors.New("menu request rejected without an error"))
				}
				return bad(rejection{result.Error.Code, result.Error.Message})
			}
			return result, fds, nil
		}
	}
}

func (c *Client) Status(ctx context.Context) (Status, error) {
	conn, err := c.dial(ctx)
	if err != nil {
		return Status{}, err
	}
	defer conn.Close()
	if err := send(conn, map[string]any{"protocol": 2, "operation": "status"}, -1); err != nil {
		return Status{}, err
	}
	result, fds, err := receive(conn)
	for _, fd := range fds {
		unix.Close(fd)
	}
	if err != nil {
		return Status{}, err
	}
	if len(fds) != 0 {
		return Status{}, errors.New("status returned a descriptor")
	}
	if result.MenuDisplay == nil {
		return Status{}, nil
	}
	s := *result.MenuDisplay
	if !s.Available {
		return s, nil
	}
	if s.Generation == 0 || s.Width != Width || s.Height != Height || s.Stride != Stride || s.ByteCount != FrameBytes ||
		s.SlotBytes != SlotBytes || s.Slots != Slots || s.Format != Format {
		return Status{}, errors.New("unsupported menu geometry")
	}
	return s, nil
}

// StartupStatus reads runtime state and preserves session focus and display
// errors for a launcher restarting while a machine remains active.
func (c *Client) StartupStatus(ctx context.Context) (StartupStatus, error) {
	conn, err := c.dial(ctx)
	if err != nil {
		return StartupStatus{}, err
	}
	defer conn.Close()
	pid, start, err := startupRuntimePeer(conn)
	if err != nil {
		return StartupStatus{}, err
	}
	if err = send(conn, map[string]any{"protocol": 2, "operation": "status"}, -1); err != nil {
		return StartupStatus{}, err
	}
	result, fds, err := receive(conn)
	for _, fd := range fds {
		unix.Close(fd)
	}
	if err != nil {
		return StartupStatus{}, err
	}
	if len(fds) != 0 {
		return StartupStatus{}, errors.New("status returned a descriptor")
	}
	if result.State == "" || result.Error != nil {
		return StartupStatus{}, errors.New("runtime state unavailable")
	}
	pidAfter, startAfter, err := startupRuntimePeer(conn)
	if err != nil || pidAfter != pid || startAfter != start {
		return StartupStatus{}, errors.New("runtime process changed during startup observation")
	}
	observed := StartupStatus{State: result.State, Plane: result.MenuDisplay, RuntimePID: pid, RuntimeStart: start}
	if result.ActivePackage != nil {
		observed.PackageID = result.ActivePackage.PackageID
	}
	if result.Generation != nil {
		observed.Generation = *result.Generation
	}
	if p := observed.Plane; p != nil {
		if p.Error != nil {
			return StartupStatus{}, errors.New("runtime display state unavailable")
		}
		if p.Session && (!p.availablePresent || (p.Focus != "machine" && p.Focus != "launcher") || (!p.Available && p.Focus != "machine")) {
			return StartupStatus{}, errors.New("runtime session plane state incomplete")
		}
	}
	return observed, nil
}

// startupRuntimePeer uses the already-connected runtime socket, so a
// reused package/generation from a restarted daemon cannot be silently
// accepted as the earlier observation.
func startupRuntimePeer(conn *net.UnixConn) (int, string, error) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return 0, "", err
	}
	var cred *unix.Ucred
	var inner error
	if err = raw.Control(func(fd uintptr) { cred, inner = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED) }); err != nil {
		return 0, "", err
	}
	if inner != nil || cred == nil || cred.Pid <= 0 || cred.Uid != uint32(os.Geteuid()) {
		return 0, "", errors.New("runtime peer identity unavailable")
	}
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", cred.Pid))
	if err != nil {
		return 0, "", err
	}
	end := strings.LastIndexByte(string(data), ')')
	if end < 0 {
		return 0, "", errors.New("invalid runtime process stat")
	}
	fields := strings.Fields(string(data[end+1:]))
	if len(fields) < 20 || fields[0] == "Z" || fields[0] == "X" || fields[19] == "" {
		return 0, "", errors.New("runtime process is not live")
	}
	return int(cred.Pid), fields[19], nil
}

// SetDisplayRefresh gives the local runtime the HDMI refresh rate, 50 or
// 60 Hz, for this and every later core. ErrUnsupported means what is loaded
// now outputs 60 Hz only; the runtime still remembers the rate.
func (c *Client) SetDisplayRefresh(ctx context.Context, hz int) error {
	conn, err := c.dial(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := send(conn, map[string]any{"protocol": 2, "operation": "display_refresh", "refresh_hz": hz}, -1); err != nil {
		return err
	}
	_, fds, err := receive(conn)
	for _, fd := range fds {
		unix.Close(fd)
	}
	if err == nil && len(fds) != 0 {
		return errors.New("display_refresh returned a descriptor")
	}
	return err
}

// DisplayEDID is the raw EDID the FPGA read from the display, or nil when the
// display gave none. ErrUnsupported means what is loaded now does not read it.
func (c *Client) DisplayEDID(ctx context.Context) ([]byte, error) {
	conn, err := c.dial(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	if err := send(conn, map[string]any{"protocol": 2, "operation": "display_edid"}, -1); err != nil {
		return nil, err
	}
	result, fds, err := receive(conn)
	for _, fd := range fds {
		unix.Close(fd)
	}
	if err != nil {
		return nil, err
	}
	if len(fds) != 0 || result.DisplayEDID == nil {
		return nil, errors.New("invalid display_edid reply")
	}
	switch result.DisplayEDID.Result {
	case "complete":
		return hex.DecodeString(result.DisplayEDID.Hex)
	case "none", "no_acknowledge":
		return nil, nil
	}
	return nil, fmt.Errorf("display EDID is not ready: %s", result.DisplayEDID.Result)
}

// MaxMenuAudioFrames caps a single menu_audio PCM burst to the hardware FIFO depth.
const MaxMenuAudioFrames = 2048

// PlayMenuAudio sends a short non-blocking 48 kHz interleaved stereo signed
// 16-bit PCM burst to the local runtime's menu_audio endpoint.
func (c *Client) PlayMenuAudio(ctx context.Context, pcm48kStereo []int16) error {
	if c == nil || len(pcm48kStereo) < 2 {
		return nil
	}
	frames := len(pcm48kStereo) / 2
	if frames > MaxMenuAudioFrames {
		frames = MaxMenuAudioFrames
	}
	raw := make([]byte, frames*4)
	for i := 0; i < frames*2; i++ {
		binary.LittleEndian.PutUint16(raw[i*2:], uint16(pcm48kStereo[i]))
	}
	b64 := base64.StdEncoding.EncodeToString(raw)

	reqCtx := ctx
	if reqCtx == nil {
		reqCtx = context.Background()
	}
	reqCtx, cancel := context.WithTimeout(reqCtx, 150*time.Millisecond)
	defer cancel()

	conn, err := c.dial(reqCtx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := send(conn, map[string]any{
		"protocol":  2,
		"operation": "menu_audio",
		"pcm_b64":   b64,
	}, -1); err != nil {
		return err
	}
	_, fds, err := receive(conn)
	for _, fd := range fds {
		unix.Close(fd)
	}
	if err != nil {
		return err
	}
	if len(fds) != 0 {
		return errors.New("menu_audio returned a descriptor")
	}
	return nil
}
