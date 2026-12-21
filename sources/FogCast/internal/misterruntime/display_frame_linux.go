//go:build linux

package misterruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"time"

	"github.com/fes-system/fes/sources/software/protocol"
	"golang.org/x/sys/unix"
)

const requiredCaptureFrameSeals = unix.F_SEAL_SEAL | unix.F_SEAL_SHRINK | unix.F_SEAL_GROW | unix.F_SEAL_WRITE

type protocol2CaptureFrameControl interface {
	CaptureFrame(context.Context, string) (protocol.CapturedFrame, error)
}

type captureFrameEnvelope struct {
	Source        string `json:"source"`
	CaptureFormat string `json:"capture_format"`
	PixelFormat   string `json:"pixel_format"`
	Width         uint32 `json:"width"`
	Height        uint32 `json:"height"`
	Stride        uint32 `json:"stride"`
	ByteCount     uint32 `json:"byte_count"`
	Sequence      uint32 `json:"sequence"`
	MonotonicNS   uint64 `json:"monotonic_ns"`
}

func (c *Client) CaptureFrame(ctx context.Context, source string) (protocol.CapturedFrame, error) {
	if c == nil || c.socketPath == "" {
		return protocol.CapturedFrame{}, errRuntimeConnection
	}
	if source == "" {
		source = protocol.DisplayFrameSourceAuto
	}
	switch source {
	case protocol.DisplayFrameSourceAuto, protocol.DisplayFrameSourceRaw, protocol.DisplayFrameSourceDisplay:
	default:
		return protocol.CapturedFrame{}, errInvalidRuntimeRequest
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", c.socketPath)
	if err != nil {
		return protocol.CapturedFrame{}, contextOr(ctx, errRuntimeConnection)
	}
	defer conn.Close()
	u, ok := conn.(*net.UnixConn)
	if !ok {
		return protocol.CapturedFrame{}, errRuntimeConnection
	}
	deadline := time.Now().Add(5 * time.Second)
	if user, hasUser := ctx.Deadline(); hasUser && user.Before(deadline) {
		deadline = user
	}
	if err := u.SetDeadline(deadline); err != nil {
		return protocol.CapturedFrame{}, errRuntimeDeadline
	}
	stopCancel := relayContextCancellation(ctx, u)
	defer stopCancel()

	reqBytes, err := json.Marshal(struct {
		Protocol  int    `json:"protocol"`
		Operation string `json:"operation"`
		Source    string `json:"source"`
	}{2, "capture_frame", source})
	if err != nil {
		return protocol.CapturedFrame{}, errInvalidRuntimeRequest
	}
	reqBytes = append(reqBytes, '\n')
	if _, err := writePayloadCount(u, reqBytes); err != nil {
		return protocol.CapturedFrame{}, contextOr(ctx, errRuntimeRequestWrite)
	}

	line, fds, err := readResponseWithFD(u)
	defer func() {
		for _, fd := range fds {
			_ = unix.Close(fd)
		}
	}()
	if err != nil {
		return protocol.CapturedFrame{}, contextOr(ctx, err)
	}
	return decodeCaptureFrameResponse(line, fds)
}

func readResponseWithFD(conn *net.UnixConn) ([]byte, []int, error) {
	var line []byte
	var fds []int
	fail := func(err error) ([]byte, []int, error) {
		for _, fd := range fds {
			_ = unix.Close(fd)
		}
		return nil, nil, err
	}
	var buf [4096]byte
	var oob [128]byte
	for {
		n, oobn, flags, _, err := conn.ReadMsgUnix(buf[:], oob[:])
		if err != nil {
			return fail(errRuntimeResponseRead)
		}
		if n == 0 {
			return fail(errRuntimeMissingNewline)
		}
		if flags&(unix.MSG_TRUNC|unix.MSG_CTRUNC) != 0 {
			return fail(errInvalidRuntimeResponse)
		}
		if oobn > 0 {
			msgs, err := unix.ParseSocketControlMessage(oob[:oobn])
			if err != nil {
				return fail(errInvalidRuntimeResponse)
			}
			for _, msg := range msgs {
				if msg.Header.Level != unix.SOL_SOCKET || msg.Header.Type != unix.SCM_RIGHTS {
					return fail(errInvalidRuntimeResponse)
				}
				got, err := unix.ParseUnixRights(&msg)
				if err != nil {
					return fail(errInvalidRuntimeResponse)
				}
				for _, fd := range got {
					unix.CloseOnExec(fd)
				}
				fds = append(fds, got...)
			}
			if len(fds) > 1 {
				return fail(errInvalidRuntimeResponse)
			}
		}
		line = append(line, buf[:n]...)
		if len(line) > MaximumLineBytes {
			return fail(errRuntimeResponseTooLong)
		}
		if end := bytes.IndexByte(line, '\n'); end >= 0 {
			if end != len(line)-1 {
				return fail(errInvalidRuntimeResponse)
			}
			return line, fds, nil
		}
	}
}

func decodeCaptureFrameResponse(line []byte, fds []int) (protocol.CapturedFrame, error) {
	var envelope map[string]json.RawMessage
	if rejectDuplicateJSONNames(line) != nil || json.Unmarshal(line, &envelope) != nil {
		return protocol.CapturedFrame{}, errInvalidRuntimeResponse
	}
	var meta captureFrameEnvelope
	hasMeta := false
	if raw, ok := envelope["frame_capture"]; ok {
		if json.Unmarshal(raw, &meta) != nil {
			return protocol.CapturedFrame{}, errInvalidRuntimeResponse
		}
		hasMeta = true
		delete(envelope, "frame_capture")
	}
	base, err := json.Marshal(envelope)
	if err != nil {
		return protocol.CapturedFrame{}, errInvalidRuntimeResponse
	}
	response, err := decodeProtocol2Response(base)
	if err != nil {
		return protocol.CapturedFrame{}, errInvalidRuntimeResponse
	}
	if !response.OK || response.Error != nil {
		if len(fds) != 0 {
			return protocol.CapturedFrame{}, errInvalidRuntimeResponse
		}
		return protocol.CapturedFrame{}, mapProtocol2Error(response.Error)
	}
	if !hasMeta || len(fds) != 1 {
		return protocol.CapturedFrame{}, errInvalidRuntimeResponse
	}
	if meta.PixelFormat != protocol.DisplayFramePixelFormatRGB24 ||
		meta.Width == 0 || meta.Height == 0 ||
		meta.Stride != meta.Width*3 ||
		uint64(meta.ByteCount) != uint64(meta.Stride)*uint64(meta.Height) ||
		meta.ByteCount > protocol.MaxDisplayFrameBytes {
		return protocol.CapturedFrame{}, errInvalidRuntimeResponse
	}
	switch meta.Source {
	case protocol.DisplayFrameSourceRaw, protocol.DisplayFrameSourceDisplay, protocol.DisplayFrameSourceMenu:
	default:
		return protocol.CapturedFrame{}, errInvalidRuntimeResponse
	}

	fd := fds[0]
	seals, err := unix.FcntlInt(uintptr(fd), unix.F_GET_SEALS, 0)
	if err != nil || (seals&requiredCaptureFrameSeals) != requiredCaptureFrameSeals {
		return protocol.CapturedFrame{}, errInvalidRuntimeResponse
	}
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil || stat.Size != int64(meta.ByteCount) {
		return protocol.CapturedFrame{}, errInvalidRuntimeResponse
	}
	dupFD, err := unix.FcntlInt(uintptr(fd), unix.F_DUPFD_CLOEXEC, 0)
	if err != nil {
		return protocol.CapturedFrame{}, errInvalidRuntimeResponse
	}
	file := os.NewFile(uintptr(dupFD), "fes-capture-frame")
	defer file.Close()
	data := make([]byte, meta.ByteCount)
	if _, err := io.ReadFull(io.NewSectionReader(file, 0, int64(meta.ByteCount)), data); err != nil {
		return protocol.CapturedFrame{}, errInvalidRuntimeResponse
	}

	out := protocol.CapturedFrame{
		Meta: protocol.DisplayFrameMetadata{
			Source:        meta.Source,
			CaptureFormat: meta.CaptureFormat,
			PixelFormat:   meta.PixelFormat,
			Width:         meta.Width,
			Height:        meta.Height,
			Stride:        meta.Stride,
			Sequence:      meta.Sequence,
			MonotonicNS:   meta.MonotonicNS,
		},
		Data:        data,
		ContentType: "application/octet-stream",
	}
	if response.ActivePackage != nil {
		out.Meta.CoreID = response.ActivePackage.Descriptor.Core.ID
		out.Meta.PackageID = response.ActivePackage.PackageID
	}
	if response.Generation != nil {
		out.Meta.Generation = *response.Generation
	}
	return out, nil
}

func (r *Runtime) CaptureFrame(ctx context.Context, source string) (protocol.CapturedFrame, *protocol.APIError) {
	control, ok := r.control.(protocol2CaptureFrameControl)
	if !ok {
		return protocol.CapturedFrame{}, unsupportedOperationError()
	}
	frame, err := control.CaptureFrame(ctx, source)
	if err != nil {
		var apiErr *protocol.APIError
		if errors.As(err, &apiErr) {
			return protocol.CapturedFrame{}, apiErr
		}
		if errors.Is(err, errInvalidRuntimeRequest) {
			return protocol.CapturedFrame{}, protocol.DisplayFrameRequestError("invalid frame source")
		}
		return protocol.CapturedFrame{}, unavailableError()
	}
	return frame, nil
}
