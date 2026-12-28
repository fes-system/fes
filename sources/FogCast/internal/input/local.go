package input

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/fes-system/fes/sources/software/internal/bridge"
	"github.com/fes-system/fes/sources/software/internal/localhid"
	"github.com/fes-system/fes/sources/software/internal/localsocket"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/remoteinput"
)

// DefaultLocalInputSocket is the kit-local feed. It is a root-only unix
// socket, mode 0600, and is not reachable from the network. Any root process
// on the kit can write it; that is the same authority that owns the hardware.
const DefaultLocalInputSocket = "/run/fogcast/local-input.sock"

var errNoCore = errors.New("runtime core is not bound")

// localCoreObserveTimeout bounds the runtime status read taken while
// deliverLocal holds the input lifecycle lock. ServeLocalInput's context
// lasts for the agent process, and the runtime client sets a socket deadline
// only when that context has one. 250ms matches the health timeout
// mister-agent uses for the same Protocol2 status read. A stalled reply
// drops the frame and releases the lock.
const localCoreObserveTimeout = 250 * time.Millisecond

// Cache idle and unbound active observations alike. A ports binding retains
// its exact package generation; unbound routes must recheck whether the core
// still runs, and idle polls must not issue IPC for each input frame.
const localCoreObserveTTL = 250 * time.Millisecond

// localCoreWriteTimeout bounds set_keyboard and set_controller calls made
// while deliverLocal still holds the lifecycle lock. It matches
// localCoreObserveTimeout: both calls sit on that lock, and a stalled
// runtime reply must drop the frame on the same budget as a stalled status
// read. The host stream does not use this bound. Controller posts there
// keep mister-agent's 2s deadline when the caller has no tighter one, and
// host keyboard posts are not taken under this lock.
const localCoreWriteTimeout = localCoreObserveTimeout

func listenLocalInput(path string) (net.Listener, error) {
	if path == "" {
		return nil, errors.New("local input socket path is empty")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	// Umask is process-wide. Restore it as soon as Listen returns so the
	// socket is created 0600 and later files keep the caller's mask.
	// A chmod after Listen is too late: Dial succeeds as soon as the socket
	// exists. umask 0177 makes that first mode 0600; 0077 would leave 0700
	// until chmod, which the concurrent dial can still observe.
	listener, err := localsocket.Listen(path, 0o177)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = listener.Close()
		_ = os.Remove(path)
		return nil, err
	}
	return listener, nil
}

// ServeLocalInput accepts raw input frames on a unix socket and delivers them
// into the same sink as the host stream. It is not an HTTP route and it does
// not consult the kit lease. The feed drops frames while no runtime core is
// bound, and while core replacement holds the input lifecycle lock. A key
// release for an already bound HID generation is still delivered when the
// probe that would confirm the core fails. Closing the connection releases
// only the local source. The listener serves one writer synchronously: that
// writer must close before its successor can send.
func (c *TargetController) ServeLocalInput(ctx context.Context, path string) error {
	if c == nil {
		return errors.New("input controller is closed")
	}
	if ctx == nil {
		return errors.New("local input context is required")
	}
	c.localMu.Lock()
	if c.localClosed || c.localStarting || c.localLn != nil {
		c.localMu.Unlock()
		return errors.New("local input listener is already active or closed")
	}
	c.localStarting = true
	c.localMu.Unlock()
	listener, err := listenLocalInput(path)
	if err != nil {
		c.localMu.Lock()
		c.localStarting = false
		c.localMu.Unlock()
		return err
	}
	c.localMu.Lock()
	c.localStarting = false
	if c.localClosed {
		c.localMu.Unlock()
		_ = listener.Close()
		_ = os.Remove(path)
		return net.ErrClosed
	}
	c.localLn = listener
	c.localPath = path
	c.localMu.Unlock()
	go func() {
		<-ctx.Done()
		c.closeLocal()
	}()
	defer c.closeLocal()
	return c.serveLocalConnections(ctx, listener)
}

// serveLocalConnections owns one reader at a time; tests can supply an
// in-memory listener without opening a local socket or input device.
func (c *TargetController) serveLocalConnections(ctx context.Context, listener net.Listener) error {
	c.localMu.Lock()
	c.localRecoveryFrozen = true
	recoveryRequired := c.localRecoveryEnabled.Load()
	if recoveryRequired {
		c.localV2Guard.Store(true)
	}
	c.localMu.Unlock()
	if recoveryRequired {
		probe, cancel := context.WithTimeout(ctx, localRecoveryBudget)
		_, _ = c.ObserveLocalStartupRecovery(probe)
		cancel()
	}
	for {
		conn, err := listener.Accept()
		if err != nil {
			if ctx.Err() != nil || c.localIsClosed() || errors.Is(err, net.ErrClosed) {
				return nil
			}
			continue
		}
		c.readLocal(ctx, conn, recoveryRequired)
	}
}

func (c *TargetController) localIsClosed() bool {
	c.localMu.Lock()
	defer c.localMu.Unlock()
	return c.localClosed
}

func (c *TargetController) closeLocal() {
	c.localMu.Lock()
	c.localClosed = true
	listener := c.localLn
	conn := c.localConn
	path := c.localPath
	c.localLn = nil
	c.localConn = nil
	c.localPath = ""
	c.localMu.Unlock()
	if conn != nil {
		_ = conn.Close()
	}
	if listener != nil {
		_ = listener.Close()
	}
	if path != "" {
		_ = os.Remove(path)
	}
}

func (c *TargetController) readLocal(ctx context.Context, conn net.Conn, recoveryRequired bool) {
	c.localMu.Lock()
	if c.localClosed {
		c.localMu.Unlock()
		_ = conn.Close()
		return
	}
	c.localConn = conn
	c.localMu.Unlock()
	var active *localDelegation
	var v2 *localhid.SourceSession
	recovered := false
	var lastControlRequest uint64
	defer func() {
		c.localMu.Lock()
		if c.localConn == conn {
			c.localConn = nil
		}
		c.localMu.Unlock()
		_ = conn.Close()
		if v2 != nil && v2.Active() {
			c.retireV2Source(ctx, v2)
		}
		if active != nil {
			c.retireDelegatedLocal(ctx, *active)
		}
		if c.ports != nil {
			if c.localV2Guard.Load() {
				c.retireLocalNonHID(ctx)
			} else {
				_ = c.ports.releaseSource(sourceLocal)
			}
		}
	}()
	reader := bufio.NewReaderSize(conn, bridge.MaxFrameBytes)
	tracker := protocol.SequenceTracker{}
	firstRecord := true
	for {
		if ctx.Err() != nil {
			return
		}
		_ = conn.SetReadDeadline(time.Now().Add(time.Second))
		line, control, err := readLocalControlLine(reader)
		if err != nil {
			if netErr, ok := err.(net.Error); ok && netErr.Timeout() && ctx.Err() == nil && !firstRecord {
				continue
			}
			return
		}
		firstRecord = false
		var delegation *localDelegation
		if control {
			var header struct {
				Version *uint8 `json:"version"`
			}
			if json.Unmarshal(line, &header) != nil {
				return
			}
			if header.Version != nil {
				// Keep the entire v2 receiver unavailable until startup recovery
				// and the native sender are deliberately enabled together.
				// In particular, rejected v2 traffic must not latch the raw
				// keyboard fence on an otherwise legacy listener.
				if !recoveryRequired {
					return
				}
				if *header.Version != 2 {
					c.localV2Guard.Store(true)
					return
				}
				req, err := localhid.ReadRequest(bufio.NewReader(bytes.NewReader(line)))
				if err != nil {
					c.localV2Guard.Store(true)
					return
				}
				if recoveryRequired {
					if req.Request <= lastControlRequest {
						continue
					}
					lastControlRequest = req.Request
					if req.Op == "recover" {
						busy := active != nil || (v2 != nil && v2.Active())
						reply, err := c.localRecoveryReply(ctx, req, busy)
						if err != nil || writeV2Reply(conn, reply) != nil {
							return
						}
						recovered = reply.Status == "reader-drained" || reply.Status == "startup-retired"
						continue
					}
					if !recovered {
						if req.Op == "begin" {
							if err := writeV2Reply(conn, localhid.Reply{Version: 2, Op: "begin", Request: req.Request, Status: "quarantined"}); err != nil {
								return
							}
						}
						continue
					}
				}
				// A newcomer must not retire an existing legacy source. It can
				// retry after that writer explicitly retires or disconnects.
				if active != nil && v2 == nil {
					if req.Op == "begin" {
						if err := writeV2Reply(conn, localhid.Reply{Version: 2, Op: "begin", Request: req.Request, Status: "quarantined"}); err != nil {
							return
						}
					}
					continue
				}
				c.localV2Guard.Store(true)
				if v2 == nil {
					v2 = localhid.NewSourceSession(delegatedV2Backend{controller: c})
				}
				call, cancel := context.WithTimeout(ctx, 3*time.Second)
				reply, err := v2.Handle(call, req)
				cancel()
				if err != nil {
					// A stale token cannot retire the currently owned source.
					// A rejected BEGIN without a source is explicitly unavailable.
					if req.Op == "begin" && !v2.Active() {
						if err := writeV2Reply(conn, localhid.Reply{Version: 2, Op: "begin", Request: req.Request, Status: "quarantined"}); err != nil {
							return
						}
					}
					continue
				}
				if err := writeV2Reply(conn, reply); err != nil {
					return
				}
				continue
			}
			delegation, err = readLocalDelegation(bufio.NewReader(bytes.NewReader(line)))
			if err != nil {
				return
			}
		}
		if delegation != nil {
			if c.localLeases == nil {
				return
			}
			if delegation.Operation == "reset" {
				if active != nil && sameLocalDelegation(*active, *delegation) {
					c.retireDelegatedLocal(ctx, *active)
					active = nil
				}
				continue
			}
		}
		frame, err := protocol.DecodeInputFrame(reader, bridge.MaxFrameBytes)
		if err != nil {
			// A partial record cannot be resumed safely after a timeout.
			return
		}
		if delegation != nil && (frame.Header.Type != protocol.InputTypeInput || !delegatedKeyboardFrame(frame)) {
			return
		}
		if delegation != nil && active != nil && !sameLocalDelegation(*active, *delegation) {
			// A stale, malformed, or unauthorized newcomer cannot neutralize
			// the active keyboard source. Recheck again at delivery below.
			if olderLocalDelegation(*active, *delegation) || c.validateLocalDelegation(ctx, *delegation) != nil {
				continue
			}
			c.retireDelegatedLocal(ctx, *active)
			active = nil
		}
		if frame.Header.Type == protocol.InputTypePing {
			frame.Header.Type = protocol.InputTypePong
			frame.ServerMonoNS = uint64(time.Now().UnixNano())
			wire, err := protocol.EncodeInputFrame(frame)
			if err != nil {
				return
			}
			if _, err := conn.Write(wire); err != nil {
				return
			}
			continue
		}
		if frame.Header.Type != protocol.InputTypeInput {
			continue
		}
		if recoveryRequired && !recovered {
			c.localDrops.Add(1)
			continue
		}
		if c.localV2Guard.Load() && !delegatedV2RawAllowed(frame) {
			c.localDrops.Add(1)
			continue
		}
		if frame.Device == 2 {
			if accepted, _ := tracker.ObserveTransient(frame.Seq); !accepted {
				continue
			}
			frame = mergeWaitingMouse(reader, &tracker, frame)
		} else {
			tracker.Observe(frame.Seq)
		}
		if delegation != nil {
			active = delegation
			if err := c.deliverDelegatedLocal(ctx, frame, *delegation); err != nil {
				c.retireDelegatedLocal(ctx, *active)
				active = nil
			}
		} else {
			// Raw pad/mouse events can share this socket, but a raw key must
			// never take over an active generation-bound keyboard source.
			if active != nil && keyboardFrame(frame) {
				continue
			}
			departure := remoteinput.IsLocalPlayerDeparture(frameEvent(frame))
			var leaseCtx context.Context
			var leaseDone func()
			if departure && c.localLeases != nil {
				status := c.localLeases.Status()
				leaseCtx, leaseDone, _ = c.localLeases.BeginLocalInput(status.Generation)
			}
			err := c.deliverLocal(ctx, frame)
			if leaseDone != nil {
				leaseDone()
			}
			if err != nil && departure {
				// This is neutral-only retry for the same player marker. Keep
				// the sole reader until it confirms or shutdown interrupts it.
				if !c.retryLocalDeparture(ctx, frame, leaseCtx) {
					return
				}
			}
		}
		c.warnLocalDrops()
	}
}
