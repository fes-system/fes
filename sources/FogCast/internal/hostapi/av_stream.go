package hostapi

import (
	"context"
	"errors"
	"image"
	"io"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/fes-system/fes/sources/software/internal/avmux"
	"github.com/fes-system/fes/sources/software/protocol"
)

var avStreamStartupTimeout = 10 * time.Second

const (
	maxConcurrentAVStreams = 4
	avStreamWriteTimeout   = 10 * time.Second
	avVideoQueueCap        = 4
	avAudioQueueCap        = 16
)

type avVideoPacket struct {
	hdr  protocol.RawStreamFrameHeader
	jpeg []byte
	err  error
}

type avAudioPacket struct {
	hdr protocol.RawAudioStreamHeader
	pcm []byte
	err error
}

func parseAVStreamOptions(r *http.Request) (protocol.AVStreamOptions, error) {
	q := r.URL.Query()
	opts := protocol.AVStreamOptions{
		Source: q.Get("source"),
		Format: q.Get("format"),
	}
	if rawFPS := q.Get("fps"); rawFPS != "" {
		parsed, err := strconv.Atoi(rawFPS)
		if err != nil {
			return opts, protocol.DisplayFrameRequestError("fps must be an integer")
		}
		opts.FPS = parsed
	}
	if rawQ := q.Get("quality"); rawQ != "" {
		parsed, err := strconv.Atoi(rawQ)
		if err != nil {
			return opts, protocol.DisplayFrameRequestError("quality must be an integer")
		}
		opts.Quality = parsed
	}
	opts = opts.Normalize()
	if err := opts.Validate(); err != nil {
		return opts, err
	}
	return opts, nil
}

func registerAVStreamRoutes(mux *http.ServeMux, service Service) {
	avStreamSlots := make(chan struct{}, maxConcurrentAVStreams)
	mux.HandleFunc("GET /api/v1/session/av/stream", func(w http.ResponseWriter, r *http.Request) {
		target := r.URL.Query().Get("target")
		if !configuredSessionTarget(service, target) {
			writeError(w, http.StatusNotFound, string(protocol.CodeTargetNotFound), "target is not configured")
			return
		}
		opts, err := parseAVStreamOptions(r)
		if err != nil {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
			return
		}
		displaySvc, okDisplay := service.(displayFrameHostService)
		audioSvc, okAudio := service.(audioStreamHostService)
		if !okDisplay || !okAudio {
			writeError(w, http.StatusNotImplemented, string(protocol.CodeUnsupportedOperation), "multiplexed A/V capture is unsupported")
			return
		}

		select {
		case avStreamSlots <- struct{}{}:
			defer func() { <-avStreamSlots }()
		default:
			writeError(w, http.StatusServiceUnavailable, string(protocol.CodeBusy), "too many concurrent A/V streams")
			return
		}

		streamCtx, cancel := context.WithCancel(r.Context())
		defer cancel()

		// Bound both upstream connection setup and initial packet reads so a
		// stalled target cannot hold an A/V stream slot indefinitely.
		startupTimer := time.AfterFunc(avStreamStartupTimeout, cancel)
		defer startupTimer.Stop()

		videoResp, err := displaySvc.OpenDisplayStream(streamCtx, target, protocol.DisplayStreamOptions{
			Source: opts.Source,
			Format: protocol.DisplayStreamFormatRaw,
			FPS:    opts.FPS,
		})
		if err != nil {
			if r.Context().Err() == nil && streamCtx.Err() != nil {
				writeAVStreamError(w, &protocol.APIError{
					Code:    protocol.CodeMiSTerUnavailable,
					Message: "timed out opening A/V display stream",
				})
				return
			}
			writeAVStreamError(w, err)
			return
		}
		audioResp, err := audioSvc.OpenAudioStream(streamCtx, target, protocol.AudioStreamOptions{
			Format: protocol.AudioStreamFormatFESA,
		})
		if err != nil {
			_ = videoResp.Body.Close()
			if r.Context().Err() == nil && streamCtx.Err() != nil {
				writeAVStreamError(w, &protocol.APIError{
					Code:    protocol.CodeMiSTerUnavailable,
					Message: "timed out opening A/V audio stream",
				})
				return
			}
			writeAVStreamError(w, err)
			return
		}

		closeUpstreams := func() {
			cancel()
			_ = videoResp.Body.Close()
			_ = audioResp.Body.Close()
		}
		defer closeUpstreams()

		// Fetch and validate both initial packets concurrently before committing
		// HTTP 200 so startup errors return a clean JSON error status.
		firstVideoCh := make(chan avVideoPacket, 1)
		firstAudioCh := make(chan avAudioPacket, 1)
		var scratch *image.RGBA
		var startWG sync.WaitGroup
		startWG.Add(2)
		go func() {
			defer startWG.Done()
			hdr, rgb, readErr := avmux.ReadFESFFrame(videoResp.Body)
			if readErr != nil {
				firstVideoCh <- avVideoPacket{err: readErr}
				return
			}
			jpegData, nextScratch, encErr := avmux.EncodeRGB24JPEG(rgb, int(hdr.Width), int(hdr.Height), opts.Quality, scratch)
			scratch = nextScratch
			firstVideoCh <- avVideoPacket{hdr: hdr, jpeg: jpegData, err: encErr}
		}()
		go func() {
			defer startWG.Done()
			hdr, pcm, readErr := avmux.ReadFESAChunk(audioResp.Body)
			firstAudioCh <- avAudioPacket{hdr: hdr, pcm: pcm, err: readErr}
		}()

		var (
			firstVideo avVideoPacket
			firstAudio avAudioPacket
			haveVideo  bool
			haveAudio  bool
			startErr   error
		)
		for (!haveVideo || !haveAudio) && startErr == nil {
			select {
			case v := <-firstVideoCh:
				if v.err != nil {
					startErr = v.err
					break
				}
				firstVideo = v
				haveVideo = true
			case a := <-firstAudioCh:
				if a.err != nil {
					startErr = a.err
					break
				}
				firstAudio = a
				haveAudio = true
			case <-streamCtx.Done():
				startErr = streamCtx.Err()
			}
		}
		if !startupTimer.Stop() || startErr != nil || streamCtx.Err() != nil {
			closeUpstreams()
			startWG.Wait()
			writeAVStreamError(w, &protocol.APIError{
				Code:    protocol.CodeMiSTerUnavailable,
				Message: "failed to read initial A/V stream packets",
			})
			return
		}
		startWG.Wait()

		cfg := avmux.MKVConfig{
			Width:      firstVideo.hdr.Width,
			Height:     firstVideo.hdr.Height,
			SampleRate: firstAudio.hdr.SampleRate,
			Channels:   firstAudio.hdr.Channels,
			BitDepth:   16,
		}
		mw, err := avmux.NewMKVWriter(w, cfg)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "INTERNAL", "failed to initialize A/V muxer")
			return
		}

		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Type", protocol.AVStreamContentTypeMKV)
		w.Header().Set(protocol.DisplayFrameSourceHeader, firstVideo.hdr.Source)
		w.Header().Set(protocol.DisplayFrameWidthHeader, strconv.FormatUint(uint64(firstVideo.hdr.Width), 10))
		w.Header().Set(protocol.DisplayFrameHeightHeader, strconv.FormatUint(uint64(firstVideo.hdr.Height), 10))
		w.Header().Set(protocol.AudioStreamSampleRateHeader, strconv.FormatUint(uint64(firstAudio.hdr.SampleRate), 10))
		w.Header().Set(protocol.AudioStreamChannelsHeader, strconv.FormatUint(uint64(firstAudio.hdr.Channels), 10))
		w.Header().Set(protocol.AudioStreamSampleFormatHeader, protocol.AudioSampleFormat)
		for _, name := range []string{
			protocol.DisplayFrameCoreIDHeader,
			protocol.DisplayFramePackageIDHeader,
			protocol.DisplayFrameGenerationHeader,
		} {
			if v := videoResp.Header.Get(name); v != "" {
				w.Header().Set(name, v)
			} else if v := audioResp.Header.Get(name); v != "" {
				w.Header().Set(name, v)
			}
		}
		w.WriteHeader(http.StatusOK)

		rc := http.NewResponseController(w)
		flusher, _ := w.(http.Flusher)

		_ = rc.SetWriteDeadline(time.Now().Add(avStreamWriteTimeout))
		if err := mw.WriteHeader(cfg); err != nil {
			return
		}

		baseMonoNS := firstVideo.hdr.MonoNS
		if firstAudio.hdr.MonoNS < baseMonoNS {
			baseMonoNS = firstAudio.hdr.MonoNS
		}
		var lastVideoPTS, lastAudioPTS int64
		writeVideo := func(pkt avVideoPacket) error {
			pts := avmux.AlignTimestampMS(pkt.hdr.MonoNS, baseMonoNS)
			if pts < lastVideoPTS {
				pts = lastVideoPTS
			}
			lastVideoPTS = pts
			_ = rc.SetWriteDeadline(time.Now().Add(avStreamWriteTimeout))
			if err := mw.WriteVideo(pts, pkt.jpeg); err != nil {
				return err
			}
			if flusher != nil {
				flusher.Flush()
			}
			return nil
		}
		writeAudio := func(pkt avAudioPacket) error {
			pts := avmux.AlignTimestampMS(pkt.hdr.MonoNS, baseMonoNS)
			if pts < lastAudioPTS {
				pts = lastAudioPTS
			}
			lastAudioPTS = pts
			_ = rc.SetWriteDeadline(time.Now().Add(avStreamWriteTimeout))
			if err := mw.WriteAudio(pts, pkt.pcm); err != nil {
				return err
			}
			if flusher != nil {
				flusher.Flush()
			}
			return nil
		}

		if firstVideo.hdr.MonoNS <= firstAudio.hdr.MonoNS {
			if err := writeVideo(firstVideo); err != nil {
				return
			}
			if err := writeAudio(firstAudio); err != nil {
				return
			}
		} else {
			if err := writeAudio(firstAudio); err != nil {
				return
			}
			if err := writeVideo(firstVideo); err != nil {
				return
			}
		}

		videoCh := make(chan avVideoPacket, avVideoQueueCap)
		audioCh := make(chan avAudioPacket, avAudioQueueCap)
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			for {
				hdr, rgb, readErr := avmux.ReadFESFFrame(videoResp.Body)
				if readErr != nil {
					select {
					case videoCh <- avVideoPacket{err: readErr}:
					case <-streamCtx.Done():
					}
					return
				}
				jpegData, nextScratch, encErr := avmux.EncodeRGB24JPEG(rgb, int(hdr.Width), int(hdr.Height), opts.Quality, scratch)
				scratch = nextScratch
				select {
				case videoCh <- avVideoPacket{hdr: hdr, jpeg: jpegData, err: encErr}:
				case <-streamCtx.Done():
					return
				}
				if encErr != nil {
					return
				}
			}
		}()
		go func() {
			defer wg.Done()
			for {
				hdr, pcm, readErr := avmux.ReadFESAChunk(audioResp.Body)
				if readErr != nil {
					select {
					case audioCh <- avAudioPacket{err: readErr}:
					case <-streamCtx.Done():
					}
					return
				}
				select {
				case audioCh <- avAudioPacket{hdr: hdr, pcm: pcm}:
				case <-streamCtx.Done():
					return
				}
			}
		}()
		defer func() {
			closeUpstreams()
			wg.Wait()
		}()

		for videoCh != nil || audioCh != nil {
			select {
			case <-streamCtx.Done():
				return
			case v := <-videoCh:
				if v.err != nil {
					if errors.Is(v.err, io.EOF) {
						videoCh = nil
						continue
					}
					return
				}
				if err := writeVideo(v); err != nil {
					return
				}
			case a := <-audioCh:
				if a.err != nil {
					if errors.Is(a.err, io.EOF) {
						audioCh = nil
						continue
					}
					return
				}
				if err := writeAudio(a); err != nil {
					return
				}
			}
		}
	})
}

func writeAVStreamError(w http.ResponseWriter, err error) {
	var apiErr *protocol.APIError
	if errors.As(err, &apiErr) && apiErr.Code == protocol.CodeMiSTerUnavailable {
		writeError(w, http.StatusServiceUnavailable, string(apiErr.Code), apiErr.Message)
		return
	}
	writeSessionError(w, err)
}
