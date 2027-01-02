// SPDX-License-Identifier: GPL-3.0-or-later

package de25engine

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

const menuFramePrepDeadline = 5 * time.Second

// ServeListener serves Protocol-2 line-delimited JSON requests from ln until ctx is cancelled.
func ServeListener(ctx context.Context, ln net.Listener, engine *Engine) error {
	if ctx == nil || ln == nil || engine == nil {
		return errors.New("de25engine: nil ServeListener argument")
	}
	var (
		mu     sync.Mutex
		active = make(map[net.Conn]struct{})
		closed bool
	)
	go func() {
		<-ctx.Done()
		_ = ln.Close()
		mu.Lock()
		closed = true
		for c := range active {
			_ = c.Close()
		}
		mu.Unlock()
	}()
	var wg sync.WaitGroup
	defer wg.Wait()
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("de25engine: accept: %w", err)
		}
		mu.Lock()
		if closed {
			mu.Unlock()
			_ = conn.Close()
			return nil
		}
		active[conn] = struct{}{}
		mu.Unlock()
		wg.Add(1)
		go func(c net.Conn) {
			defer wg.Done()
			defer func() {
				mu.Lock()
				delete(active, c)
				mu.Unlock()
				_ = c.Close()
			}()
			handleConn(ctx, c, engine)
		}(conn)
	}
}

// ServeUnix binds a root-only (0600) Unix domain socket at socketPath and serves
// Protocol-2 requests until ctx is cancelled.
func ServeUnix(ctx context.Context, socketPath string, engine *Engine) error {
	if socketPath == "" || !filepath.IsAbs(socketPath) {
		return errors.New("de25engine: socket path must be absolute")
	}
	if err := os.MkdirAll(filepath.Dir(socketPath), 0o700); err != nil {
		return fmt.Errorf("de25engine: mkdir socket dir: %w", err)
	}
	_ = os.Remove(socketPath)
	ln, err := net.Listen("unix", socketPath)
	if err != nil {
		return fmt.Errorf("de25engine: listen %s: %w", socketPath, err)
	}
	defer func() {
		_ = ln.Close()
		_ = os.Remove(socketPath)
	}()
	if err := os.Chmod(socketPath, 0o600); err != nil {
		return fmt.Errorf("de25engine: chmod %s: %w", socketPath, err)
	}
	return ServeListener(ctx, ln, engine)
}

func handleConn(ctx context.Context, conn net.Conn, engine *Engine) {
	reader := bufio.NewReaderSize(conn, MaxLineBytes+1)
	line, isPrefix, err := reader.ReadLine()
	if err != nil {
		if !errors.Is(err, io.EOF) {
			writeResponse(conn, engine.errorResponse("invalid_request", err.Error(), "request"))
		}
		return
	}
	if isPrefix || len(line) >= MaxLineBytes {
		writeResponse(conn, engine.errorResponse("invalid_request", "request exceeds 65536 bytes", "request"))
		return
	}
	var req Request
	if err := json.Unmarshal(line, &req); err != nil {
		writeResponse(conn, engine.errorResponse("invalid_request", fmt.Sprintf("invalid JSON: %v", err), "request"))
		return
	}
	if engine.hasDisplay() && req.Protocol == ProtocolVersion && (req.Operation == "menu_frame_grant" || req.Operation == "menu_frame_begin") {
		engine.handleFrame(conn, reader, req)
		return
	}
	if req.Protocol == ProtocolVersion && req.Operation == "menu_frame_begin" {
		deadline := engine.menuPrepDeadline()
		_ = conn.SetDeadline(time.Now().Add(deadline))
		defer func() { _ = conn.SetDeadline(time.Time{}) }()
		resp, prep := engine.BeginMenuFrame(ctx, req)
		writeResponse(conn, resp)
		if !resp.OK || prep == nil {
			if prep != nil {
				prep.Abort()
			}
			return
		}
		committed := false
		defer func() {
			if !committed {
				prep.Abort()
			}
		}()
		nextLine, nextPrefix, readErr := reader.ReadLine()
		if readErr != nil {
			return
		}
		if nextPrefix || len(nextLine) >= MaxLineBytes {
			writeResponse(conn, engine.errorResponse("invalid_request", "request exceeds 65536 bytes", "request"))
			return
		}
		var commitReq Request
		if err := json.Unmarshal(nextLine, &commitReq); err != nil {
			writeResponse(conn, engine.errorResponse("invalid_request", fmt.Sprintf("invalid JSON: %v", err), "request"))
			return
		}
		if commitReq.Protocol != ProtocolVersion || commitReq.Operation != "menu_frame_commit" {
			writeResponse(conn, engine.errorResponse("invalid_request", "menu_frame_begin connection expects menu_frame_commit", "request"))
			return
		}
		commitResp := engine.CommitPreparedMenuFrame(ctx, req.ExpectedGeneration, prep, commitReq)
		committed = commitResp.OK
		writeResponse(conn, commitResp)
		return
	}
	if req.Protocol == ProtocolVersion && (req.Operation == "capture_audio" || req.Operation == "capture_frame" || req.Operation == "dreamcast_framebuffer") {
		var (
			resp    Response
			payload []byte
			fdName  string
		)
		switch req.Operation {
		case "capture_audio":
			resp, payload = engine.CaptureAudio(ctx, req)
			fdName = "fes-audio-capture"
		case "capture_frame":
			resp, payload = engine.CaptureFrame(ctx, req)
			fdName = "fes-frame-capture"
		default:
			resp, payload = engine.DreamcastFramebuffer(ctx, req)
			fdName = "fes-dreamcast-field"
		}
		if resp.OK {
			if uc, ok := conn.(*net.UnixConn); ok {
				fd, fdErr := createSealedMemfd(fdName, payload)
				if fdErr != nil {
					writeResponse(conn, engine.errorResponse("io_failed", fmt.Sprintf("memfd: %v", fdErr), "capture"))
					return
				}
				defer func() { _ = unix.Close(fd) }()
				data, mErr := json.Marshal(resp)
				if mErr != nil {
					return
				}
				data = append(data, '\n')
				_, _, _ = uc.WriteMsgUnix(data, unix.UnixRights(fd), nil)
				return
			}
		}
		writeResponse(conn, resp)
		return
	}
	writeResponse(conn, engine.Handle(ctx, req))
}

func writeResponse(w io.Writer, resp Response) {
	data, err := json.Marshal(resp)
	if err != nil {
		return
	}
	data = append(data, '\n')
	_, _ = w.Write(data)
}
