package kitsoftware

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// overlayEnv returns base plus overlay, with overlay keys replacing the
// same names from base. Explicit supervisor settings such as
// XDG_CONFIG_HOME then win over the inherited HOME=/ environment.
func overlayEnv(base []string, overlay ...string) []string {
	drop := make(map[string]struct{}, len(overlay))
	for _, kv := range overlay {
		key, _, ok := strings.Cut(kv, "=")
		if ok {
			drop[key] = struct{}{}
		}
	}
	out := make([]string, 0, len(base)+len(overlay))
	for _, kv := range base {
		key, _, ok := strings.Cut(kv, "=")
		if ok {
			if _, skip := drop[key]; skip {
				continue
			}
		}
		out = append(out, kv)
	}
	return append(out, overlay...)
}

func (c *ProcessController) start(path string, args []string, env []string, role string) error {
	p, err := c.spawn(path, args, env, role)
	if err != nil {
		return err
	}
	c.children = append(c.children, p)
	return nil
}

// spawn starts one supervised process in its own process group. start adds
// it to the service group; the host is kept apart from that group.
func (c *ProcessController) spawn(path string, args []string, env []string, role string) (*child, error) {
	cmd := exec.Command(path, args...)
	cmd.Env = overlayEnv(os.Environ(), env...)
	output := c.Output
	if output == nil {
		output = os.Stdout
	}
	cmd.Stdout = output
	cmd.Stderr = output
	// SupervisorLog makes os/exec copy output through a pipe. Another
	// writer can keep it open after Process.Wait reaps the child, blocking
	// done and even the recovery tick that would clean up its group.
	// With exec.Command this bounds only post-exit drain, leaving most of
	// StopKillGrace for the actual exit. Stop still verifies group removal.
	cmd.WaitDelay = 250 * time.Millisecond
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	p := &child{
		cmd:     cmd,
		done:    make(chan struct{}),
		path:    path,
		args:    append([]string(nil), args...),
		env:     append([]string(nil), env...),
		role:    role,
		started: time.Now(),
	}
	pid := cmd.Process.Pid
	go func() {
		p.err = cmd.Wait()
		p.exited = time.Now()
		name := filepath.Base(path)
		if role != "" {
			name = role + " " + name
		}
		log.Printf("software process %s pid %d exited: %v", name, pid, p.err)
		close(p.done)
	}()
	return p, nil
}

func (c *ProcessController) Start(ctx context.Context, id string, r Request) error {
	// Factory trial startup calls Start directly. Engine paths always prepare
	// before their bounded stop/start window; retries reuse that preparation.
	c.mu.Lock()
	missing := c.prepared == nil || c.prepared.id != id
	c.mu.Unlock()
	if missing {
		if err := c.Verify(ctx, id); err != nil {
			return err
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.children) != 0 {
		return errors.New("old software processes have not been stopped")
	}
	root, err := c.preparedPath(ctx, id)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(c.RunDir, 0700); err != nil {
		return err
	}
	current := filepath.Join(c.RunDir, "current")
	if err := os.Remove(current + ".tmp"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Symlink(root, current+".tmp"); err != nil {
		return err
	}
	if err := os.Rename(current+".tmp", current); err != nil {
		return err
	}
	ready := filepath.Join(c.RunDir, "launcher-ready.json")
	if err := os.Remove(ready); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	claim, err := json.Marshal(c.Admission.Claim(r))
	if err != nil {
		return err
	}
	env := []string{"FES_SOFTWARE_MANAGED=1", "FES_SOFTWARE_BUNDLE_ID=" + id, "FES_SOFTWARE_BASE_IDENTITY=" + c.BaseIdentity, "FES_SOFTWARE_READY_FILE=" + ready}
	if r.ID != "" {
		env = append(env, "FES_SOFTWARE_REQUEST="+string(claim))
	}
	if c.holdRecoveryClaims {
		// The agent closes its execution fence before listening. A later
		// supervisor sample confirms the same fence; this env is what closes
		// it before the first claim can be served.
		env = append(env, "FES_SOFTWARE_RECOVERY_FENCE=1")
	}
	// Idle/menu core packages belong to the OS/core library, not the userspace
	// bundle. Preserve their explicit immutable selection.
	selection, err := os.ReadFile("/usr/share/mister-runtime/selections/fes-menu.package.toml")
	if err != nil {
		return fmt.Errorf("software supervisor requires factory menu selection: %w", err)
	}
	menuID := ""
	for _, line := range strings.Split(string(selection), "\n") {
		parts := strings.SplitN(line, "=", 2)
		if len(parts) == 2 && strings.TrimSpace(parts[0]) == "package_id" {
			menuID = strings.Trim(strings.TrimSpace(parts[1]), "\"'")
			break
		}
	}
	if len(menuID) != 64 || strings.Trim(menuID, "0123456789abcdef") != "" {
		return errors.New("invalid menu package selection")
	}
	configPath := c.AgentConfig
	if configPath == "" {
		configPath = AgentConfigPath
	}
	configWait := c.AgentConfigWait
	if configWait <= 0 {
		configWait = AgentConfigWait
	}
	if err := waitForAgentConfig(ctx, configPath, configWait); err != nil {
		return err
	}
	// Create the state directory only when its FAT parent already exists.
	// MkdirAll would otherwise create /media/fat on a host that reached
	// this line. A failure is logged and the group still starts; tenfoot
	// keeps running and logs its own write failure once.
	stateParent := filepath.Dir(PersistentStateDir)
	if st, err := os.Stat(stateParent); err != nil || !st.IsDir() {
		if err == nil {
			err = fmt.Errorf("%s is not a directory", stateParent)
		}
		log.Printf("software state directory %s: parent unavailable: %v", PersistentStateDir, err)
	} else if err := os.MkdirAll(PersistentStateDir, 0o755); err != nil {
		log.Printf("software state directory %s: %v", PersistentStateDir, err)
	}
	env = append(env, "XDG_CONFIG_HOME="+PersistentStateDir, "XDG_STATE_HOME="+PersistentStateDir)
	if err := c.start(filepath.Join(root, "bin/mister-runtime"), []string{"--menu-package", "/usr/share/mister-runtime/core-packages/" + menuID, menuID}, env, roleRuntime); err != nil {
		return err
	}
	// Native initialization owns FPGA programming and completes before its
	// protocol socket opens. Preserve diagnostic services after a completed
	// physical failure; Healthy still requires native idle before acceptance.
	if err := c.startAgentAfterNativeInitialization(ctx, c.children[len(c.children)-1],
		filepath.Join(root, "bin/mister-agent"), []string{"--config", configPath}, env,
		"/run/mister-runtime.sock", readNativeStatus); err != nil {
		return err
	}
	// Confirm the fence before the launcher probe. A claim that lands during
	// that probe would be stopped with the group if the probe fails.
	if c.holdRecoveryClaims {
		if err := c.confirmRecoveryClaims(ctx); err != nil {
			_ = c.stopLocked(ctx)
			return err
		}
	}
	if err := c.start(filepath.Join(root, "bin/fogcast-tenfoot"), launcherArgs(), env, roleLauncher); err != nil {
		_ = c.stopLocked(ctx)
		return err
	}
	c.active = id
	c.planHostLocked(root, env)
	// The launcher waits for session status before its first frame, so the
	// local host must start during activation, before readiness can be met.
	// A failed spawn remains retryable through the independent supervisor.
	if err := c.superviseHostLocked(); err != nil {
		log.Printf("software host start: %v", err)
	}
	return nil
}

func launcherArgs() []string {
	return []string{"-config", "/media/fat/fogcast/launcher.json", "-gfx", "menu-display", "-menu-socket", "/run/mister-runtime.sock", "-input", "auto", "-api", "http://127.0.0.1:8787", "-kit-host"}
}

// nativeStatusProbe is injected only by in-package tests. Production always
// authenticates the socket peer to the child PID, start time and executable.
type nativeStatusProbe func(context.Context, string, int, string, string) (nativeStatus, error)

// Called with c.mu held. No new timeout is created: native startup and the
// remaining service group share the Engine's one startup deadline. A failure
// leaves the child owned and admission fenced for the Engine's recovery path.
func (c *ProcessController) startAgentAfterNativeInitialization(ctx context.Context, runtime *child, path string, args, env []string, socket string, probe nativeStatusProbe) error {
	if err := waitNativeInitialization(ctx, runtime, socket, probe); err != nil {
		return err
	}
	if err := c.start(path, args, env, roleAgent); err != nil {
		_ = c.stopLocked(ctx)
		return err
	}
	return nil
}

func waitNativeInitialization(ctx context.Context, runtime *child, socket string, probe nativeStatusProbe) error {
	identity, err := processStartTime(runtime.cmd.Process.Pid)
	if err != nil {
		return fmt.Errorf("runtime startup process unavailable: %w", err)
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		select {
		case <-runtime.done:
			return fmt.Errorf("runtime exited during native initialization: %w", ErrProcessExited)
		default:
		}
		status, err := probe(ctx, socket, runtime.cmd.Process.Pid, identity, runtime.path)
		if contextErr := ctx.Err(); contextErr != nil {
			return contextErr
		}
		select {
		case <-runtime.done:
			return fmt.Errorf("runtime exited during native initialization: %w", ErrProcessExited)
		default:
		}
		if err == nil {
			idle := status.State == "idle" && status.Error == nil
			failed := status.State == "reboot_required" && status.Error != nil && status.Error.Code == "idle_failed" && status.Error.Phase == "recovery"
			if !status.OK || status.Execution != "none" || (!idle && !failed) {
				return fmt.Errorf("runtime native initialization is not complete: state=%s execution=%s error=%v", status.State, status.Execution, status.Error)
			}
			return nil
		}
		if !errors.Is(err, os.ErrNotExist) && !errors.Is(err, syscall.ECONNREFUSED) {
			return fmt.Errorf("runtime startup status failed: %w", err)
		}
		timer := time.NewTimer(50 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-runtime.done:
			timer.Stop()
			return fmt.Errorf("runtime exited during native initialization: %w", ErrProcessExited)
		case <-timer.C:
		}
	}
}

func waitForAgentConfig(ctx context.Context, path string, wait time.Duration) error {
	deadline := time.Now().Add(wait)
	for {
		if _, err := os.Stat(path); err == nil {
			return nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !time.Now().Before(deadline) {
			return fmt.Errorf("mister-agent: writable FAT configuration did not appear within %s", wait)
		}
		timer := time.NewTimer(20 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

// ServiceFault reports an accepted exit while RecoverAcceptedExits brings the
// launcher or the whole group back. Operators can inspect this through the base
// supervisor's local socket.
func (c *ProcessController) ServiceFault() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pendingGroup != "" {
		return "supervisor is restarting the service group"
	}
	for _, p := range c.children {
		select {
		case <-p.done:
			if p.role == roleLauncher && launcherPeersAlive(c.children) {
				return fmt.Sprintf("%s exited: %v; supervisor is restarting the launcher", filepath.Base(p.path), p.err)
			}
			if p.role == roleAgent || p.role == roleRuntime {
				return fmt.Sprintf("%s exited: %v; supervisor is restarting the service group", filepath.Base(p.path), p.err)
			}
			return fmt.Sprintf("%s exited: %v; explicit supervisor restart required", filepath.Base(p.path), p.err)
		default:
		}
	}
	if c.active == "" {
		return "kit software services are not running"
	}
	return ""
}

// HostFault reports a kit host that exited and is being restarted. It is
// kept apart from ServiceFault: the host is not part of activation, so its
// fault must not refuse software uploads or activations.
func (c *ProcessController) HostFault() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.host == nil {
		return ""
	}
	select {
	case <-c.host.done:
		return fmt.Sprintf("%s host exited: %v; supervisor is restarting the host", filepath.Base(c.host.path), c.host.err)
	default:
		return ""
	}
}

func launcherPeersAlive(children []*child) bool {
	if len(children) != 3 {
		return false
	}
	for _, p := range children[:2] {
		if p.role != roleRuntime && p.role != roleAgent {
			return false
		}
		select {
		case <-p.done:
			return false
		default:
		}
	}
	return true
}

// RestartExitedLauncher replaces a dead accepted launcher. The runtime and
// agent stay up, so an execution lease is not dropped and the menu can return.
// RecoverAcceptedExits is the supervisor entry point. It uses this when both
// peers are alive, and restarts the whole group when the agent or runtime exits.
// The exited launcher's process group is terminated and confirmed gone before
// the replacement starts. If that group cannot be cleared, the launcher stays
// owned so Stop refuses activation and the next call retries.
// Called with no controller lock held.
func (c *ProcessController) RestartExitedLauncher() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.restartExitedLauncherLocked()
}

func (c *ProcessController) restartExitedLauncherLocked() error {
	if c.active == "" || !launcherPeersAlive(c.children) {
		// A dead runtime must not abandon descendants of the launcher that
		// already exited. Keep ownership and retry until that group is gone.
		if launcher := exitedLauncher(c.children); launcher != nil {
			if err := c.confirmLauncherGroup(launcher); err != nil {
				return err
			}
		}
		return nil
	}
	launcher := c.children[2]
	if launcher.role != roleLauncher {
		return nil
	}
	select {
	case <-launcher.done:
	default:
		if time.Since(launcher.started) >= launcherStableLife {
			c.launcherDelay = launcherRestartMin
		}
		c.clearLauncherReap()
		return nil
	}
	if err := c.confirmLauncherGroup(launcher); err != nil {
		return err
	}
	delay := c.launcherDelay
	if delay < launcherRestartMin {
		delay = launcherRestartMin
	}
	if !c.launcherRestart.IsZero() && time.Since(c.launcherRestart) < delay {
		return nil
	}
	log.Printf("restarting launcher after %s exited: %v", filepath.Base(launcher.path), launcher.err)
	// Measure the life the launcher had, not the time since it started: the
	// backoff wait itself would otherwise count as stable life.
	lived := launcher.exited.Sub(launcher.started)
	c.children = c.children[:2]
	if err := c.start(launcher.path, launcher.args, launcher.env, roleLauncher); err != nil {
		c.children = append(c.children, launcher)
		return err
	}
	c.clearLauncherReap()
	c.launcherRestart = time.Now()
	if launcher.failedReadiness || lived < launcherStableLife {
		if c.launcherDelay < launcherRestartMin {
			c.launcherDelay = launcherRestartMin
		} else if c.launcherDelay < launcherRestartMax {
			c.launcherDelay *= 2
		}
	} else {
		c.launcherDelay = launcherRestartMin
	}
	if err := os.Remove(filepath.Join(c.RunDir, "launcher-ready.json")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func exitedLauncher(children []*child) *child {
	for i := len(children) - 1; i >= 0; i-- {
		p := children[i]
		if p.role != roleLauncher {
			continue
		}
		select {
		case <-p.done:
			return p
		default:
		}
	}
	return nil
}

// clearLauncherReap forgets the service groups' reap deadlines once the
// launcher is settled. The host's deadline is kept: its group is reaped by
// superviseHostLocked on the same tick.
func (c *ProcessController) clearLauncherReap() {
	for pid := range c.reaps {
		if c.host == nil || pid != c.host.cmd.Process.Pid {
			delete(c.reaps, pid)
		}
	}
}

func (c *ProcessController) clearReap(pid int) {
	delete(c.reaps, pid)
}

// confirmLauncherGroup signals an exited child's process group and returns nil
// only after that group is gone. The direct child is already reaped; descendants
// that inherited the group are not visible to a later Stop once this child is
// dropped. Launcher and group restarts both use it. Each process group keeps
// its own term and kill deadline, so a group that is already gone does not
// restart the clock on a descendant that is still alive.
func (c *ProcessController) confirmLauncherGroup(p *child) error {
	pid := p.cmd.Process.Pid
	if pid <= 1 {
		return fmt.Errorf("invalid process group %d", pid)
	}
	err := syscall.Kill(-pid, 0)
	if errors.Is(err, syscall.ESRCH) {
		c.clearReap(pid)
		return nil
	}
	if err != nil {
		return err
	}
	if c.reaps == nil {
		c.reaps = make(map[int]groupReap)
	}
	state := c.reaps[pid]
	now := time.Now()
	if state.term.IsZero() {
		state.term = now
		c.reaps[pid] = state
		if err := syscall.Kill(-pid, syscall.SIGTERM); err != nil && !errors.Is(err, syscall.ESRCH) {
			return err
		}
		return c.awaitLauncherGroup(pid)
	}
	if now.Sub(state.term) < StopTermGrace {
		return fmt.Errorf("process group %d still exists", pid)
	}
	if state.kill.IsZero() {
		state.kill = now
		c.reaps[pid] = state
	}
	if err := syscall.Kill(-pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		return err
	}
	if err := c.awaitLauncherGroup(pid); err != nil {
		if now.Sub(state.kill) < StopKillGrace {
			return fmt.Errorf("process group %d still exists", pid)
		}
		return err
	}
	return nil
}

func (c *ProcessController) awaitLauncherGroup(pid int) error {
	deadline := time.Now().Add(launcherGroupReapPoll)
	for {
		err := syscall.Kill(-pid, 0)
		if errors.Is(err, syscall.ESRCH) {
			c.clearReap(pid)
			return nil
		}
		if err != nil {
			return err
		}
		if !time.Now().Before(deadline) {
			return fmt.Errorf("process group %d still exists", pid)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
