//go:build linux

package misterruntime

import (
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

type protocol2CaptureAudioControl interface {
	CaptureAudio(context.Context, uint32) (protocol.CapturedAudio, error)
}

type captureAudioEnvelope struct {
	Source        string `json:"source"`
	SampleRate    uint32 `json:"sample_rate"`
	Channels      uint16 `json:"channels"`
	SampleFormat  string `json:"sample_format"`
	Frames        uint32 `json:"frames"`
	ByteCount     uint32 `json:"byte_count"`
	FirstSequence uint32 `json:"first_sequence"`
	Sequence      uint32 `json:"sequence"`
	MonotonicNS   uint64 `json:"monotonic_ns"`
}

func (c *Client) CaptureAudio(ctx context.Context, afterSeq uint32) (protocol.CapturedAudio, error) {
	if c == nil || c.socketPath == "" {
		return protocol.CapturedAudio{}, errRuntimeConnection
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", c.socketPath)
	if err != nil {
		return protocol.CapturedAudio{}, contextOr(ctx, errRuntimeConnection)
	}
	defer conn.Close()
	u, ok := conn.(*net.UnixConn)
	if !ok {
		return protocol.CapturedAudio{}, errRuntimeConnection
	}
	deadline := time.Now().Add(5 * time.Second)
	if user, hasUser := ctx.Deadline(); hasUser && user.Before(deadline) {
		deadline = user
	}
	if err := u.SetDeadline(deadline); err != nil {
		return protocol.CapturedAudio{}, errRuntimeDeadline
	}
	stopCancel := relayContextCancellation(ctx, u)
	defer stopCancel()

	reqBytes, err := json.Marshal(struct {
		Protocol  int    `json:"protocol"`
		Operation string `json:"operation"`
		AfterSeq  uint32 `json:"after_seq"`
	}{2, "capture_audio", afterSeq})
	if err != nil {
		return protocol.CapturedAudio{}, errInvalidRuntimeRequest
	}
	reqBytes = append(reqBytes, '\n')
	if _, err := writePayloadCount(u, reqBytes); err != nil {
		return protocol.CapturedAudio{}, contextOr(ctx, errRuntimeRequestWrite)
	}

	line, fds, err := readResponseWithFD(u)
	defer func() {
		for _, fd := range fds {
			_ = unix.Close(fd)
		}
	}()
	if err != nil {
		return protocol.CapturedAudio{}, contextOr(ctx, err)
	}
	return decodeCaptureAudioResponse(line, fds)
}

func decodeCaptureAudioResponse(line []byte, fds []int) (protocol.CapturedAudio, error) {
	var envelope map[string]json.RawMessage
	if rejectDuplicateJSONNames(line) != nil || json.Unmarshal(line, &envelope) != nil {
		return protocol.CapturedAudio{}, errInvalidRuntimeResponse
	}
	var meta captureAudioEnvelope
	hasMeta := false
	if raw, ok := envelope["audio_capture"]; ok {
		if json.Unmarshal(raw, &meta) != nil {
			return protocol.CapturedAudio{}, errInvalidRuntimeResponse
		}
		hasMeta = true
		delete(envelope, "audio_capture")
	}
	base, err := json.Marshal(envelope)
	if err != nil {
		return protocol.CapturedAudio{}, errInvalidRuntimeResponse
	}
	response, err := decodeProtocol2Response(base)
	if err != nil {
		return protocol.CapturedAudio{}, errInvalidRuntimeResponse
	}
	if !response.OK || response.Error != nil {
		if len(fds) != 0 {
			return protocol.CapturedAudio{}, errInvalidRuntimeResponse
		}
		return protocol.CapturedAudio{}, mapProtocol2Error(response.Error)
	}
	if !hasMeta || len(fds) != 1 {
		return protocol.CapturedAudio{}, errInvalidRuntimeResponse
	}
	if meta.SampleFormat != protocol.AudioSampleFormat ||
		meta.SampleRate != protocol.AudioSampleRate ||
		meta.Channels != protocol.AudioChannels ||
		meta.Frames == 0 ||
		meta.FirstSequence == 0 ||
		uint64(meta.ByteCount) != uint64(meta.Frames)*uint64(meta.Channels)*2 ||
		meta.ByteCount > protocol.MaxAudioChunkBytes {
		return protocol.CapturedAudio{}, errInvalidRuntimeResponse
	}
	switch meta.Source {
	case "pcm1", "pcm2", "fpga_fifo", "silence":
	default:
		return protocol.CapturedAudio{}, errInvalidRuntimeResponse
	}

	fd := fds[0]
	seals, err := unix.FcntlInt(uintptr(fd), unix.F_GET_SEALS, 0)
	if err != nil || (seals&requiredCaptureFrameSeals) != requiredCaptureFrameSeals {
		return protocol.CapturedAudio{}, errInvalidRuntimeResponse
	}
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil || stat.Size != int64(meta.ByteCount) {
		return protocol.CapturedAudio{}, errInvalidRuntimeResponse
	}
	dupFD, err := unix.FcntlInt(uintptr(fd), unix.F_DUPFD_CLOEXEC, 0)
	if err != nil {
		return protocol.CapturedAudio{}, errInvalidRuntimeResponse
	}
	file := os.NewFile(uintptr(dupFD), "fes-capture-audio")
	defer file.Close()
	data := make([]byte, meta.ByteCount)
	if _, err := io.ReadFull(io.NewSectionReader(file, 0, int64(meta.ByteCount)), data); err != nil {
		return protocol.CapturedAudio{}, errInvalidRuntimeResponse
	}

	out := protocol.CapturedAudio{
		Meta: protocol.AudioChunkMetadata{
			Source:        meta.Source,
			SampleRate:    meta.SampleRate,
			Channels:      meta.Channels,
			SampleFormat:  meta.SampleFormat,
			Frames:        meta.Frames,
			ByteCount:     meta.ByteCount,
			FirstSequence: meta.FirstSequence,
			Sequence:      meta.Sequence,
			MonotonicNS:   meta.MonotonicNS,
		},
		Data: data,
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

func (r *Runtime) CaptureAudio(ctx context.Context, afterSeq uint32) (protocol.CapturedAudio, *protocol.APIError) {
	control, ok := r.control.(protocol2CaptureAudioControl)
	if !ok {
		return protocol.CapturedAudio{}, unsupportedOperationError()
	}
	chunk, err := control.CaptureAudio(ctx, afterSeq)
	if err != nil {
		var apiErr *protocol.APIError
		if errors.As(err, &apiErr) {
			return protocol.CapturedAudio{}, apiErr
		}
		return protocol.CapturedAudio{}, unavailableError()
	}
	return chunk, nil
}
