package kitsoftware

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// Keep three worst-case sequential service stops below the appliance watchdog's
// shutdown budget, including init's other service teardown.
const (
	StopTermGrace      = 5 * time.Second
	StopKillGrace      = 2 * time.Second
	StopGroupTimeout   = 22 * time.Second
	StopCommandTimeout = 24 * time.Second
	AgentConfigPath    = "/media/fat/fogcast/agent.toml"
	AgentConfigWait    = 30 * time.Second
	// PersistentStateDir is the writable FAT directory for kit userspace
	// state. launcher.json, agent.toml and target-id stay beside it. The
	// supervisor publishes this path as XDG_CONFIG_HOME and XDG_STATE_HOME.
	// Tenfoot stores FogCast/tenfoot.json and FogCast/rooms/<id>.state.json
	// underneath it. It is not one of the FESDATA3 bind mounts.
	PersistentStateDir = "/media/fat/fogcast/state"
	roleRuntime        = "runtime"
	roleAgent          = "agent"
	roleLauncher       = "launcher"
	launcherRestartMin = time.Second
	launcherRestartMax = 30 * time.Second
	launcherStableLife = 2 * time.Second
	// groupRestartTimeout bounds one accepted-group start. Native initialization
	// shares this deadline; the supervisor tick retries with backoff after it.
	groupRestartTimeout = 180 * time.Second
	// groupReadyStable is the uninterrupted agent, runtime and launcher
	// readiness window. It is the same interval Engine.health requires before
	// an activation is accepted.
	groupReadyStable = 10 * time.Second
	// groupReadyBudget is how long a replacement may stay up without becoming
	// ready before the supervisor stops it and retries with backoff. A runtime
	// that is already executing a session is ready, so this budget does not
	// stop that group.
	groupReadyBudget = 180 * time.Second
	// launcherGroupReapPoll is how long one restart attempt waits for init to
	// reap a just-signaled descendant. The supervisor tick retries after that.
	launcherGroupReapPoll = 200 * time.Millisecond
)

// ErrProcessExited reports that a supervised process ended before acceptance.
// Startup may retry it. After acceptance, RecoverAcceptedExits restarts a dead
// launcher alone and restarts the whole group when the runtime or agent exits.
var ErrProcessExited = errors.New("software process exited")

type child struct {
	cmd     *exec.Cmd
	done    chan struct{}
	err     error
	path    string
	args    []string
	env     []string
	role    string
	started time.Time
	// exited is when Wait returned. It is written before done closes.
	exited          time.Time
	failedReadiness bool
}

// ProcessController directly parents the kit processes. It never relies on
// shell pid files or reports a successful stop before Wait confirms termination.
type ProcessController struct {
	Resolve             func(context.Context, string) (string, error)
	Admission           *UnixAdmission
	BaseIdentity        string
	PermitUpdateBlocked bool
	RunDir              string
	// AgentConfigPath and AgentConfigWait override the FAT configuration wait.
	// Zero values use AgentConfigPath and AgentConfigWait.
	AgentConfig     string
	AgentConfigWait time.Duration
	// Output receives child stdout and stderr. Nil uses the supervisor stdout.
	Output          io.Writer
	mu              sync.Mutex
	children        []*child
	active          string
	prepared        *preparedRelease
	launcherRestart time.Time
	launcherDelay   time.Duration
	groupRestart    time.Time
	groupDelay      time.Duration
	// pendingGroup is the accepted bundle waiting to be started again after an
	// agent or runtime exit. It survives Stop, which clears active, and stays
	// set until the replacement has been ready.
	pendingGroup string
	// reaps tracks SIGTERM and SIGKILL deadlines per exited process group.
	// Probing one group must not reset another group's deadline.
	reaps map[int]groupReap
	// recoveryID is the bundle whose replacement is waiting for readiness.
	// recoveryPIDs are the processes that belong to that attempt. A later
	// activation that replaces those processes ends the wait.
	recoveryID      string
	recoveryPIDs    []int
	groupReadyBy    time.Time
	groupReadySince time.Time
	// readyStable and readyBudget override the readiness window in tests.
	readyStable time.Duration
	readyBudget time.Duration
	// now overrides the recovery clock in tests.
	now func() time.Time
	// hostPlan is how to start the kit's FogCast host for the active bundle,
	// host is the running
	// host process. It is not a member of children: its exit restarts it
	// alone, and the service group's health and recovery do not include it.
	hostPlan    *hostPlan
	host        *child
	hostRestart time.Time
	hostDelay   time.Duration
	// holdRecoveryClaims is set only while a group restart is inside Start.
	// The replacement agent closes execution claims before it serves, and Start
	// confirms that fence before the launcher probe.
	holdRecoveryClaims bool
	// Named-service restart probes and budgets are injectable for offline
	// lifecycle tests. Production leaves them nil and uses the local runtime,
	// host health API and launcher readiness marker.
	serviceRestartStable        time.Duration
	serviceRestartBudget        time.Duration
	serviceRestartPoll          time.Duration
	serviceRestartTargetIDPath  string
	serviceRestartRuntimeProbe  func(context.Context, *child) (nativeStatus, error)
	serviceRestartHostProbe     func(context.Context, string) error
	serviceRestartLauncherProbe func(context.Context, *child, string) error
	// Optional overrides for ActivationReady tests. Production leaves them zero
	// and probes the loopback kit host with http.DefaultClient.
	activationHostURL    string
	activationHostClient *http.Client
}

type groupReap struct {
	term time.Time
	kill time.Time
}

// groupRestartStart launches a replacement group after an accepted agent or
// runtime exit. request is a durable queued activation, or the zero request
// when none is queued. The zero request does not replay the boot credential.
// Its caller supplies the bounded start context. Tests replace it.
var groupRestartStart = func(c *ProcessController, ctx context.Context, id string, request Request) error {
	return c.Start(ctx, id, request)
}

// errRecoveryExecuting means the replacement processes are up and the runtime
// is already in a session. That is a live game, not a failed start.
var errRecoveryExecuting = errors.New("recovered runtime is executing")

// groupReadyProbe is one readiness sample for a replacement group. The default
// is Healthy, which requires agent and native idle plus the launcher readiness
// file. When that fails because a session is already running, the sample is
// errRecoveryExecuting. Tests replace it.
var groupReadyProbe = func(c *ProcessController, ctx context.Context, id string) error {
	err := c.Healthy(ctx, id)
	if err == nil || errors.Is(err, ErrProcessExited) {
		return err
	}
	if recoveryExecution(c, ctx, id) {
		return errRecoveryExecuting
	}
	return err
}

// closeRecoveryClaims blocks new execution claims while a replacement is still
// waiting to be accepted. Without a queued activation the agent's own admission
// fence is open, so a game could start before the idle window finishes and
// make RawIdleReady false. The fence opens only once the group is accepted.
// A nil admission is a test controller. Tests replace this.
var closeRecoveryClaims = func(c *ProcessController, ctx context.Context) error {
	if c == nil || c.Admission == nil {
		return nil
	}
	return c.Admission.FenceExecution(ctx)
}

// openRecoveryClaims allows new execution claims after recovery is accepted.
// An existing session is not revoked. Tests replace this.
var openRecoveryClaims = func(c *ProcessController, ctx context.Context) error {
	if c == nil || c.Admission == nil {
		return nil
	}
	return c.Admission.ClearExecutionFence(ctx)
}

// recoveryExecution reports a live runtime session for this replacement.
// Tests replace it.
var recoveryExecution = func(c *ProcessController, ctx context.Context, id string) bool {
	return c.runtimeExecuting(ctx, id)
}

// readRecoveryStatus is the runtime status read used to recognize a session.
// Tests replace it.
var readRecoveryStatus = readNativeStatus

func (c *ProcessController) Active() string { c.mu.Lock(); defer c.mu.Unlock(); return c.active }

func (c *ProcessController) Verify(ctx context.Context, id string) error {
	prepared, err := c.prepare(ctx, id)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.prepared = prepared // A failed verification invalidates every older preparation.
	return err
}

func (c *ProcessController) Stop(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stopLocked(ctx)
}

func (c *ProcessController) stopLocked(ctx context.Context) error {
	// The host stops alongside the launcher, so four services still fit
	// three sequential stop slots inside StopGroupTimeout.
	var hostStopped chan error
	if c.host != nil {
		hostStopped = make(chan error, 1)
		go func(host *child) { hostStopped <- stopHost(ctx, host) }(c.host)
	}
	for i := len(c.children) - 1; i >= 0; i-- {
		if err := stopChild(ctx, c.children[i]); err != nil {
			if hostStopped != nil {
				<-hostStopped
			}
			return err
		}
	}
	if hostStopped != nil {
		if err := <-hostStopped; err != nil {
			return err
		}
	}
	c.host = nil
	c.hostPlan = nil
	c.children = nil
	c.active = ""
	return os.RemoveAll(filepath.Join(c.RunDir, "launcher-ready.json"))
}

// stopHost is stopChild for the host, plus a host that already exited and
// left a process in its group: that group is killed instead of waited on.
func stopHost(ctx context.Context, p *child) error {
	select {
	case <-p.done:
	default:
		return stopChild(ctx, p)
	}
	pid := p.cmd.Process.Pid
	if err := syscall.Kill(-pid, syscall.SIGKILL); err != nil {
		if errors.Is(err, syscall.ESRCH) {
			return nil
		}
		return err
	}
	deadline := time.NewTimer(StopKillGrace)
	defer deadline.Stop()
	for {
		if err := syscall.Kill(-pid, 0); errors.Is(err, syscall.ESRCH) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return fmt.Errorf("process group %d still exists", pid)
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// stopChild terminates p's process group: SIGTERM, then SIGKILL after
// StopTermGrace, and confirms that no descendant survives.
func stopChild(ctx context.Context, p *child) error {
	select {
	case <-p.done:
	default:
		if err := syscall.Kill(-p.cmd.Process.Pid, syscall.SIGTERM); err != nil && !errors.Is(err, syscall.ESRCH) {
			return err
		}
		timer := time.NewTimer(StopTermGrace)
		select {
		case <-p.done:
			timer.Stop()
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
			if err := syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
				return err
			}
			timer = time.NewTimer(StopKillGrace)
			select {
			case <-p.done:
				timer.Stop()
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
				return fmt.Errorf("process %d has not exited", p.cmd.Process.Pid)
			}
		}
	}
	// Descendants share the dedicated process group; a surviving descendant is
	// equally unsafe even after the direct executable was reaped.
	if err := syscall.Kill(-p.cmd.Process.Pid, 0); err == nil {
		return fmt.Errorf("process group %d still exists", p.cmd.Process.Pid)
	} else if !errors.Is(err, syscall.ESRCH) {
		return err
	}
	return nil
}

func (c *ProcessController) Healthy(ctx context.Context, id string) error {
	c.mu.Lock()
	// Activation waits here for launcher readiness before the supervisor's
	// regular tick runs. Keep the independent host retrying during that wait.
	if err := c.superviseHostLocked(); err != nil {
		log.Printf("software host supervision: %v", err)
	}
	children := append([]*child(nil), c.children...)
	active := c.active
	c.mu.Unlock()
	if active != id || len(children) != 3 {
		return errors.New("software processes incomplete")
	}
	for _, p := range children {
		select {
		case <-p.done:
			return fmt.Errorf("%s exited: %v: %w", p.path, p.err, ErrProcessExited)
		default:
		}
		actual, err := os.Stat("/proc/" + strconv.Itoa(p.cmd.Process.Pid) + "/exe")
		if err != nil {
			return err
		}
		expected, err := os.Stat(p.path)
		if err != nil {
			return err
		}
		if !os.SameFile(actual, expected) {
			return errors.New("running executable differs from selected bundle")
		}
	}
	s, err := c.Admission.Status(ctx)
	if err != nil {
		return err
	}
	if s.BundleID != id || !s.RawIdleReady || (s.UpdateBlocked && !c.PermitUpdateBlocked) {
		return errors.New("agent/native readiness is not compatible idle")
	}
	b, err := os.ReadFile(filepath.Join(c.RunDir, "launcher-ready.json"))
	if err != nil {
		return err
	}
	var ready struct {
		BundleID string `json:"bundle_id"`
		PID      int    `json:"pid"`
	}
	if err := json.Unmarshal(b, &ready); err != nil {
		return err
	}
	if ready.BundleID != id || ready.PID != children[2].cmd.Process.Pid {
		return errors.New("launcher readiness does not identify selected process")
	}
	return nil
}

// StopOrphans runs once under the supervisor singleton lock. Pdeathsig terminates
// direct children if the supervisor dies; scan the explicit managed-process
// marker as well so startup never races a still-exiting old runtime.
func StopOrphans(ctx context.Context) error {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return err
	}
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= 1 || pid == os.Getpid() {
			continue
		}
		identity, err := processStartTime(pid)
		if err != nil {
			continue
		}
		environ, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "environ"))
		if err != nil {
			continue
		}
		managed := false
		for _, value := range strings.Split(string(environ), "\x00") {
			if value == "FES_SOFTWARE_MANAGED=1" {
				managed = true
			}
		}
		if !managed {
			continue
		}
		// pidfd pins the process identity; PID reuse cannot redirect this signal.
		fd, err := unix.PidfdOpen(pid, 0)
		if errors.Is(err, unix.ESRCH) {
			continue
		}
		if err != nil {
			return err
		}
		current, err := processStartTime(pid)
		if err != nil || current != identity {
			unix.Close(fd)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return errors.New("managed process identity changed before stop")
		}
		if err := unix.PidfdSendSignal(fd, unix.SIGKILL, nil, 0); err != nil && !errors.Is(err, unix.ESRCH) {
			unix.Close(fd)
			return err
		}
		deadline := time.Now().Add(5 * time.Second)
		for {
			fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
			n, e := unix.Poll(fds, 100)
			if e != nil && !errors.Is(e, unix.EINTR) {
				unix.Close(fd)
				return e
			}
			if n > 0 {
				break
			}
			if ctx.Err() != nil {
				unix.Close(fd)
				return ctx.Err()
			}
			if time.Now().After(deadline) {
				unix.Close(fd)
				return fmt.Errorf("previous process %d did not exit", pid)
			}
		}
		unix.Close(fd)
	}
	return nil
}

func processStartTime(pid int) (string, error) {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return "", err
	}
	close := strings.LastIndex(string(b), ")")
	if close < 0 {
		return "", errors.New("invalid process stat")
	}
	fields := strings.Fields(string(b)[close+1:])
	if len(fields) < 20 {
		return "", errors.New("short process stat")
	}
	return fields[19], nil
}

// CheckNoManagedProcesses is a read-only confirmation that no supervised process
// runs: after the supervisor exits, and before factory selection. A failed stop
// cannot be disguised by deleting its PID file.
func CheckNoManagedProcesses() error {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return err
	}
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= 1 || pid == os.Getpid() {
			continue
		}
		environ, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "environ"))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		for _, value := range strings.Split(string(environ), "\x00") {
			if value == "FES_SOFTWARE_MANAGED=1" {
				return fmt.Errorf("managed software process %d is still running", pid)
			}
		}
	}
	return nil
}
