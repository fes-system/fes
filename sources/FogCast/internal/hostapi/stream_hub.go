package hostapi

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/protocol"
)

const (
	displaySubQueueCap    = 2
	audioSubQueueCap      = 16
	streamHubReadBufBytes = 32 * 1024
	wavHeaderBytes        = 44
	maxMultipartPartBytes = protocol.MaxDisplayFrameBytes + 4096
)

type displayStreamKey struct {
	target  string
	source  string
	format  string
	fps     int
	quality int
}

type audioStreamKey struct {
	target string
	format string
}

// StreamHub multiplexes live display and audio streams on the host so multiple
// browser viewers share a single upstream connection per (target, options) key.
type StreamHub struct {
	mu      sync.Mutex
	display map[displayStreamKey]*sharedStream
	audio   map[audioStreamKey]*sharedStream
}

// NewStreamHub creates an empty host-side stream fan-out hub.
func NewStreamHub() *StreamHub {
	return &StreamHub{
		display: make(map[displayStreamKey]*sharedStream),
		audio:   make(map[audioStreamKey]*sharedStream),
	}
}

type sharedStream struct {
	hub        *StreamHub
	displayKey *displayStreamKey
	audioKey   *audioStreamKey

	ctx    context.Context
	cancel context.CancelFunc
	ready  chan struct{}

	mu        sync.Mutex
	body      io.Closer
	headers   http.Header
	openErr   error
	preamble  []byte
	lastFrame []byte
	subs      map[*StreamSubscription]struct{}
	closed    bool
}

// StreamSubscription receives framed or raw byte chunks from a shared upstream.
type StreamSubscription struct {
	shared   *sharedStream
	ch       chan []byte
	chClosed bool
	closed   bool
}

// Ch yields byte chunks to write to the downstream HTTP response until closed.
func (s *StreamSubscription) Ch() <-chan []byte {
	return s.ch
}

// Close detaches this subscriber and cancels the upstream if it was the last one.
func (s *StreamSubscription) Close() {
	if s == nil || s.shared == nil {
		return
	}
	sh := s.shared
	h := sh.hub
	var bodyToClose io.Closer

	h.mu.Lock()
	sh.mu.Lock()
	if !s.closed {
		s.closed = true
		delete(sh.subs, s)
		if !s.chClosed {
			s.chClosed = true
			close(s.ch)
		}
		if len(sh.subs) == 0 && !sh.closed {
			sh.closed = true
			sh.removeFromHubLocked()
			sh.cancel()
			bodyToClose = sh.body
			sh.body = nil
		}
	}
	sh.mu.Unlock()
	h.mu.Unlock()

	if bodyToClose != nil {
		_ = bodyToClose.Close()
	}
}

func (sh *sharedStream) removeFromHubLocked() {
	if sh.displayKey != nil {
		if cur, ok := sh.hub.display[*sh.displayKey]; ok && cur == sh {
			delete(sh.hub.display, *sh.displayKey)
		}
	}
	if sh.audioKey != nil {
		if cur, ok := sh.hub.audio[*sh.audioKey]; ok && cur == sh {
			delete(sh.hub.audio, *sh.audioKey)
		}
	}
}

func (sh *sharedStream) finish() {
	var bodyToClose io.Closer
	h := sh.hub
	h.mu.Lock()
	sh.mu.Lock()
	if !sh.closed {
		sh.closed = true
		sh.removeFromHubLocked()
	}
	sh.cancel()
	bodyToClose = sh.body
	sh.body = nil
	for sub := range sh.subs {
		if !sub.chClosed {
			sub.chClosed = true
			close(sub.ch)
		}
		sub.closed = true
		delete(sh.subs, sub)
	}
	sh.mu.Unlock()
	h.mu.Unlock()

	if bodyToClose != nil {
		_ = bodyToClose.Close()
	}
}

func (sh *sharedStream) setReady(headers http.Header, body io.Closer, openErr error) bool {
	var bodyToClose io.Closer
	var ok bool
	h := sh.hub
	h.mu.Lock()
	sh.mu.Lock()
	if openErr != nil {
		sh.openErr = openErr
		if !sh.closed {
			sh.closed = true
			sh.removeFromHubLocked()
		}
		sh.cancel()
		bodyToClose = body
		ok = false
	} else if sh.closed {
		// Last subscriber detached while upstream was dialing.
		bodyToClose = body
		ok = false
	} else {
		sh.headers = headers
		sh.body = body
		ok = true
	}
	close(sh.ready)
	sh.mu.Unlock()
	h.mu.Unlock()

	if bodyToClose != nil {
		_ = bodyToClose.Close()
	}
	return ok
}

func (sh *sharedStream) broadcast(chunk []byte, saveLast bool) {
	sh.mu.Lock()
	if saveLast {
		sh.lastFrame = chunk
	}
	for sub := range sh.subs {
		sub.enqueueLocked(chunk)
	}
	sh.mu.Unlock()
}

func (sh *sharedStream) setPreambleAndBroadcast(preamble []byte) {
	sh.mu.Lock()
	sh.preamble = preamble
	for sub := range sh.subs {
		sub.enqueueLocked(preamble)
	}
	sh.mu.Unlock()
}

func (s *StreamSubscription) enqueueLocked(chunk []byte) {
	if s.chClosed || s.closed {
		return
	}
	select {
	case s.ch <- chunk:
		return
	default:
	}
	// Slow subscriber: drop the oldest queued chunk to keep live latency bounded.
	select {
	case <-s.ch:
	default:
	}
	select {
	case s.ch <- chunk:
	default:
	}
}

func resolveStreamTarget(svc any, rawTarget string) string {
	if name := strings.TrimSpace(rawTarget); name != "" {
		return name
	}
	var fallback string
	if sel, ok := svc.(interface{ SelectedTargetConfig() fogcast.TargetConfig }); ok {
		cfg := sel.SelectedTargetConfig()
		if cfg.Name != "" && cfg.Enabled {
			return strings.TrimSpace(cfg.Name)
		}
		fallback = strings.TrimSpace(cfg.Name)
	}
	if sess, ok := svc.(interface{ SessionTargetName() string }); ok {
		if name := strings.TrimSpace(sess.SessionTargetName()); name != "" {
			return name
		}
	}
	return fallback
}

// SubscribeDisplay attaches to the shared display stream for (target, opts),
// opening one upstream connection if none is currently active.
func (h *StreamHub) SubscribeDisplay(
	ctx context.Context,
	svc displayFrameHostService,
	target string,
	opts protocol.DisplayStreamOptions,
) (*StreamSubscription, http.Header, error) {
	target = resolveStreamTarget(svc, target)
	key := displayStreamKey{
		target:  target,
		source:  opts.Source,
		format:  opts.Format,
		fps:     opts.FPS,
		quality: opts.Quality,
	}

	h.mu.Lock()
	sh, exists := h.display[key]
	if exists {
		sh.mu.Lock()
		if sh.closed {
			exists = false
			sh.mu.Unlock()
		} else {
			sub := &StreamSubscription{shared: sh, ch: make(chan []byte, displaySubQueueCap)}
			if sh.lastFrame != nil {
				sub.enqueueLocked(sh.lastFrame)
			}
			sh.subs[sub] = struct{}{}
			sh.mu.Unlock()
			h.mu.Unlock()
			return waitStreamReady(ctx, sh, sub)
		}
	}

	upCtx, cancel := context.WithCancel(context.Background())
	k := key
	sh = &sharedStream{
		hub:        h,
		displayKey: &k,
		ctx:        upCtx,
		cancel:     cancel,
		ready:      make(chan struct{}),
		subs:       make(map[*StreamSubscription]struct{}),
	}
	sub := &StreamSubscription{shared: sh, ch: make(chan []byte, displaySubQueueCap)}
	sh.subs[sub] = struct{}{}
	h.display[key] = sh
	h.mu.Unlock()

	go h.runDisplay(sh, svc, target, opts)
	return waitStreamReady(ctx, sh, sub)
}

// SubscribeAudio attaches to the shared audio stream for (target, opts),
// opening one upstream connection if none is currently active.
func (h *StreamHub) SubscribeAudio(
	ctx context.Context,
	svc audioStreamHostService,
	target string,
	opts protocol.AudioStreamOptions,
) (*StreamSubscription, http.Header, error) {
	target = resolveStreamTarget(svc, target)
	key := audioStreamKey{
		target: target,
		format: opts.Format,
	}

	h.mu.Lock()
	sh, exists := h.audio[key]
	if exists {
		sh.mu.Lock()
		if sh.closed {
			exists = false
			sh.mu.Unlock()
		} else {
			sub := &StreamSubscription{shared: sh, ch: make(chan []byte, audioSubQueueCap)}
			if sh.preamble != nil {
				sub.enqueueLocked(sh.preamble)
			}
			sh.subs[sub] = struct{}{}
			sh.mu.Unlock()
			h.mu.Unlock()
			return waitStreamReady(ctx, sh, sub)
		}
	}

	upCtx, cancel := context.WithCancel(context.Background())
	k := key
	sh = &sharedStream{
		hub:      h,
		audioKey: &k,
		ctx:      upCtx,
		cancel:   cancel,
		ready:    make(chan struct{}),
		subs:     make(map[*StreamSubscription]struct{}),
	}
	sub := &StreamSubscription{shared: sh, ch: make(chan []byte, audioSubQueueCap)}
	sh.subs[sub] = struct{}{}
	h.audio[key] = sh
	h.mu.Unlock()

	go h.runAudio(sh, svc, target, opts)
	return waitStreamReady(ctx, sh, sub)
}

func waitStreamReady(ctx context.Context, sh *sharedStream, sub *StreamSubscription) (*StreamSubscription, http.Header, error) {
	select {
	case <-sh.ready:
		sh.mu.Lock()
		openErr := sh.openErr
		headers := sh.headers.Clone()
		sh.mu.Unlock()
		if openErr != nil {
			sub.Close()
			return nil, nil, openErr
		}
		return sub, headers, nil
	case <-ctx.Done():
		sub.Close()
		return nil, nil, ctx.Err()
	}
}

func (h *StreamHub) runDisplay(sh *sharedStream, svc displayFrameHostService, target string, opts protocol.DisplayStreamOptions) {
	defer sh.finish()

	upstream, err := svc.OpenDisplayStream(sh.ctx, target, opts)
	if err != nil {
		sh.setReady(nil, nil, err)
		return
	}
	headers := make(http.Header)
	if ct := upstream.Header.Get("Content-Type"); ct != "" {
		headers.Set("Content-Type", ct)
	}
	if !sh.setReady(headers, upstream.Body, nil) {
		return
	}

	br := bufio.NewReaderSize(upstream.Body, streamHubReadBufBytes)
	switch opts.Format {
	case protocol.DisplayStreamFormatRaw:
		if magic, err := br.Peek(4); err == nil && string(magic) == "FESF" {
			pumpFESF(sh, br)
			return
		}
	case protocol.DisplayStreamFormatMJPEG:
		mediaType, params, err := mime.ParseMediaType(headers.Get("Content-Type"))
		if err == nil && strings.HasPrefix(strings.ToLower(mediaType), "multipart/") && params["boundary"] != "" {
			if prefix, perr := br.Peek(2); perr == nil && string(prefix) == "--" {
				pumpMJPEG(sh, br, params["boundary"])
				return
			}
		}
	}
	pumpRaw(sh, br, false)
}

func (h *StreamHub) runAudio(sh *sharedStream, svc audioStreamHostService, target string, opts protocol.AudioStreamOptions) {
	defer sh.finish()

	upstream, err := svc.OpenAudioStream(sh.ctx, target, opts)
	if err != nil {
		sh.setReady(nil, nil, err)
		return
	}
	headers := make(http.Header)
	if ct := upstream.Header.Get("Content-Type"); ct != "" {
		headers.Set("Content-Type", ct)
	}
	for _, name := range []string{
		protocol.AudioStreamSourceHeader,
		protocol.AudioStreamSampleRateHeader,
		protocol.AudioStreamChannelsHeader,
		protocol.AudioStreamSampleFormatHeader,
		protocol.AudioStreamSequenceHeader,
		protocol.DisplayFrameCoreIDHeader,
		protocol.DisplayFramePackageIDHeader,
		protocol.DisplayFrameGenerationHeader,
	} {
		if v := upstream.Header.Get(name); v != "" {
			headers.Set(name, v)
		}
	}
	if !sh.setReady(headers, upstream.Body, nil) {
		return
	}

	br := bufio.NewReaderSize(upstream.Body, streamHubReadBufBytes)
	switch opts.Format {
	case protocol.AudioStreamFormatFESA:
		if magic, err := br.Peek(4); err == nil && string(magic) == "FESA" {
			pumpFESA(sh, br)
			return
		}
	case protocol.AudioStreamFormatWAV:
		if magic, err := br.Peek(4); err == nil && string(magic) == "RIFF" {
			var wavHdr [wavHeaderBytes]byte
			n, err := io.ReadFull(br, wavHdr[:])
			if err == nil && n == wavHeaderBytes {
				preamble := make([]byte, wavHeaderBytes)
				copy(preamble, wavHdr[:])
				sh.setPreambleAndBroadcast(preamble)
				blockAlign := int(binary.LittleEndian.Uint16(wavHdr[32:34]))
				if blockAlign < 1 || blockAlign > 32 {
					blockAlign = protocol.AudioBytesPerFrame
				}
				pumpAlignedPCM(sh, br, blockAlign)
				return
			}
			if n > 0 {
				short := make([]byte, n)
				copy(short, wavHdr[:n])
				sh.broadcast(short, false)
			}
			return
		}
	}
	frameBytes := protocol.AudioBytesPerFrame
	if rawCh := strings.TrimSpace(headers.Get(protocol.AudioStreamChannelsHeader)); rawCh != "" {
		if ch, err := strconv.Atoi(rawCh); err == nil && ch >= 1 && ch <= 16 {
			frameBytes = ch * 2
		}
	}
	pumpAlignedPCM(sh, br, frameBytes)
}

func pumpFESF(sh *sharedStream, br *bufio.Reader) {
	var rawHdr [protocol.RawStreamFrameHeaderBytes]byte
	for {
		if _, err := io.ReadFull(br, rawHdr[:]); err != nil {
			return
		}
		hdr, err := protocol.DecodeRawStreamFrameHeader(rawHdr)
		if err != nil {
			return
		}
		frame := make([]byte, protocol.RawStreamFrameHeaderBytes+int(hdr.PayloadBytes))
		copy(frame[:protocol.RawStreamFrameHeaderBytes], rawHdr[:])
		if _, err := io.ReadFull(br, frame[protocol.RawStreamFrameHeaderBytes:]); err != nil {
			return
		}
		sh.broadcast(frame, true)
	}
}

func pumpFESA(sh *sharedStream, br *bufio.Reader) {
	var rawHdr [protocol.RawAudioStreamHeaderBytes]byte
	for {
		if _, err := io.ReadFull(br, rawHdr[:]); err != nil {
			return
		}
		hdr, err := protocol.DecodeRawAudioStreamHeader(rawHdr)
		if err != nil {
			return
		}
		pkt := make([]byte, protocol.RawAudioStreamHeaderBytes+int(hdr.PayloadBytes))
		copy(pkt[:protocol.RawAudioStreamHeaderBytes], rawHdr[:])
		if _, err := io.ReadFull(br, pkt[protocol.RawAudioStreamHeaderBytes:]); err != nil {
			return
		}
		sh.broadcast(pkt, false)
	}
}

func pumpMJPEG(sh *sharedStream, br *bufio.Reader, boundary string) {
	dashBoundary := "--" + boundary
	tp := textproto.NewReader(br)
	for {
		line, err := tp.ReadLine()
		if err != nil {
			return
		}
		if line == "" {
			continue
		}
		if line == dashBoundary+"--" {
			return
		}
		if line != dashBoundary {
			// Unexpected framing; fall back to raw passthrough of remaining bytes.
			return
		}
		hdr, err := tp.ReadMIMEHeader()
		if err != nil {
			return
		}
		rawCL := strings.TrimSpace(hdr.Get("Content-Length"))
		if rawCL == "" {
			// No Content-Length header: fall back to boundary-delimited multipart reader.
			var prefix bytes.Buffer
			prefix.WriteString(dashBoundary)
			prefix.WriteString("\r\n")
			for k, vals := range hdr {
				for _, v := range vals {
					prefix.WriteString(k)
					prefix.WriteString(": ")
					prefix.WriteString(v)
					prefix.WriteString("\r\n")
				}
			}
			prefix.WriteString("\r\n")
			pumpMJPEGMultipart(sh, io.MultiReader(&prefix, br), boundary)
			return
		}
		cl, err := strconv.Atoi(rawCL)
		if err != nil || cl < 0 || cl > maxMultipartPartBytes {
			return
		}
		body := make([]byte, cl)
		if _, err := io.ReadFull(br, body); err != nil {
			return
		}
		sh.broadcast(encodeMJPEGPart(boundary, hdr, body), true)
	}
}

func pumpMJPEGMultipart(sh *sharedStream, r io.Reader, boundary string) {
	mr := multipart.NewReader(r, boundary)
	for {
		part, err := mr.NextPart()
		if err != nil {
			return
		}
		body, readErr := io.ReadAll(io.LimitReader(part, maxMultipartPartBytes))
		_ = part.Close()
		if readErr != nil {
			return
		}
		sh.broadcast(encodeMJPEGPart(boundary, part.Header, body), true)
	}
}

func encodeMJPEGPart(boundary string, hdr textproto.MIMEHeader, body []byte) []byte {
	var buf bytes.Buffer
	buf.Grow(len(boundary) + len(body) + 256)
	buf.WriteString("--")
	buf.WriteString(boundary)
	buf.WriteString("\r\n")
	ct := hdr.Get("Content-Type")
	if ct == "" {
		ct = "image/jpeg"
	}
	buf.WriteString("Content-Type: ")
	buf.WriteString(ct)
	buf.WriteString("\r\n")
	buf.WriteString("Content-Length: ")
	buf.WriteString(strconv.Itoa(len(body)))
	buf.WriteString("\r\n")
	keys := make([]string, 0, len(hdr))
	for k := range hdr {
		if strings.EqualFold(k, "Content-Type") || strings.EqualFold(k, "Content-Length") {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		for _, v := range hdr[k] {
			buf.WriteString(k)
			buf.WriteString(": ")
			buf.WriteString(v)
			buf.WriteString("\r\n")
		}
	}
	buf.WriteString("\r\n")
	buf.Write(body)
	buf.WriteString("\r\n")
	return buf.Bytes()
}

func pumpAlignedPCM(sh *sharedStream, r io.Reader, frameBytes int) {
	if frameBytes <= 1 {
		pumpRaw(sh, r, false)
		return
	}
	buf := make([]byte, streamHubReadBufBytes)
	var rem []byte
	for {
		n, err := r.Read(buf)
		if n > 0 {
			var data []byte
			if len(rem) > 0 {
				data = make([]byte, len(rem)+n)
				copy(data, rem)
				copy(data[len(rem):], buf[:n])
				rem = rem[:0]
			} else {
				data = buf[:n]
			}
			alignedLen := len(data) - (len(data) % frameBytes)
			if alignedLen > 0 {
				chunk := make([]byte, alignedLen)
				copy(chunk, data[:alignedLen])
				sh.broadcast(chunk, false)
			}
			if tail := len(data) - alignedLen; tail > 0 {
				rem = append(rem[:0], data[alignedLen:]...)
			}
		}
		if err != nil {
			if len(rem) > 0 {
				tail := make([]byte, len(rem))
				copy(tail, rem)
				sh.broadcast(tail, false)
			}
			return
		}
	}
}

func pumpRaw(sh *sharedStream, r io.Reader, saveLast bool) {
	buf := make([]byte, streamHubReadBufBytes)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			chunk := make([]byte, n)
			copy(chunk, buf[:n])
			sh.broadcast(chunk, saveLast)
		}
		if err != nil {
			return
		}
	}
}
