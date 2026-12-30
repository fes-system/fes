package kitsoftware

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/appliance/software"
)

func TestLauncherUsesKitHost(t *testing.T) {
	args := strings.Join(launcherArgs(), " ")
	if !strings.Contains(args, "-api http://127.0.0.1:8787 -kit-host") {
		t.Fatalf("launcher args = %s", args)
	}
}

func TestHostEnvironmentLeavesOutActivationAndReadiness(t *testing.T) {
	got := hostEnv([]string{"FES_SOFTWARE_MANAGED=1", "FES_SOFTWARE_BUNDLE_ID=b", "FES_SOFTWARE_READY_FILE=/r", "FES_SOFTWARE_REQUEST={}", "FES_SOFTWARE_RECOVERY_FENCE=1", "XDG_STATE_HOME=/s"})
	if strings.Join(got, " ") != "FES_SOFTWARE_MANAGED=1 FES_SOFTWARE_BUNDLE_ID=b XDG_STATE_HOME=/s" {
		t.Fatalf("env %q", got)
	}
}

func TestTrialHostKeepsTemporaryStateAcrossIndependentRestart(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "bin"), 0700); err != nil {
		t.Fatal(err)
	}
	// Record what the actual restarted child receives after the controller's
	// temporary startup permission is reset and persistent storage may mount.
	path := filepath.Join(root, "arguments")
	script := []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$FES_TEST_HOST_ARGUMENTS\"\nexec sleep 60\n")
	if err := os.WriteFile(filepath.Join(root, hostExecutable), script, 0700); err != nil {
		t.Fatal(err)
	}
	c := &ProcessController{RunDir: t.TempDir(), active: "trial", PermitUpdateBlocked: true}
	defer func() { _ = c.Stop(context.Background()) }()
	env := []string{"FES_TEST_HOST_ARGUMENTS=" + path}
	c.planHostLocked(root, env)
	c.PermitUpdateBlocked = false
	checkArguments := func() {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			data, err := os.ReadFile(path)
			if err == nil && string(data) == "host\n-kit-state\n/run/fogcast/kit-host\n" {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		data, err := os.ReadFile(path)
		t.Fatalf("trial host arguments %q: %v", data, err)
	}
	if err := c.superviseHostLocked(); err != nil {
		t.Fatal(err)
	}
	checkArguments()
	first := c.host
	if err := first.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	<-first.done
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	c.hostRestart = time.Time{}
	if err := c.superviseHostLocked(); err != nil {
		t.Fatal(err)
	}
	if c.host == first {
		t.Fatal("trial host was not restarted")
	}
	checkArguments()
	if err := c.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	c.planHostLocked(root, env)
	if strings.Join(c.hostPlan.args, " ") != "host" {
		t.Fatalf("ordinary activation retained trial state: %v", c.hostPlan.args)
	}
}

func publishLauncherReady(t *testing.T, c *ProcessController, bundle string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(c.RunDir, "launcher-ready.json"), []byte(`{"bundle_id":"`+bundle+`","pid":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
}

// The host starts before launcher readiness and restarts alone; the agent,
// runtime and launcher keep running.
func TestHostStartsBeforeLauncherReadinessAndRestartsAlone(t *testing.T) {
	c := &ProcessController{RunDir: t.TempDir(), active: "accepted"}
	defer func() { _ = c.Stop(context.Background()) }()
	startSleepTrio(t, c)
	c.hostPlan = &hostPlan{path: "/bin/sleep", args: []string{"60"}}
	trio := []int{c.children[0].cmd.Process.Pid, c.children[1].cmd.Process.Pid, c.children[2].cmd.Process.Pid}
	if err := c.RecoverAcceptedExits(context.Background(), Request{}, true); err != nil {
		t.Fatal(err)
	}
	if c.host == nil {
		t.Fatal("host did not start before launcher readiness")
	}
	if _, err := os.Stat(filepath.Join(c.RunDir, "launcher-ready.json")); !os.IsNotExist(err) {
		t.Fatalf("unexpected launcher readiness marker: %v", err)
	}
	first := c.host
	if err := first.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	<-first.done
	if !strings.Contains(c.HostFault(), "restarting the host") || c.ServiceFault() != "" {
		t.Fatalf("host fault %q, service fault %q", c.HostFault(), c.ServiceFault())
	}
	deadline := time.Now().Add(5 * time.Second)
	for c.host == first && time.Now().Before(deadline) {
		if err := c.RecoverAcceptedExits(context.Background(), Request{}, true); err != nil {
			t.Fatal(err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if c.host == first {
		t.Fatal("host was not restarted")
	}
	assertProcessGone(t, first.cmd.Process.Pid)
	if len(c.children) != 3 {
		t.Fatalf("service group has %d members", len(c.children))
	}
	for i, pid := range trio {
		if c.children[i].cmd.Process.Pid != pid {
			t.Fatalf("service %d was replaced by a host restart", i)
		}
	}
	host := c.host.cmd.Process.Pid
	if err := c.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	assertProcessGone(t, host)
	if c.host != nil || c.hostPlan != nil {
		t.Fatal("Stop kept the host")
	}
}

// Activation health polling must also retry a host that dies before the
// launcher can report its first frame; the regular supervisor tick is blocked
// until activation finishes.
func TestActivationHealthRetriesHostBeforeLauncherReadiness(t *testing.T) {
	c := &ProcessController{RunDir: t.TempDir(), active: "accepted", hostPlan: &hostPlan{path: "/bin/sleep", args: []string{"60"}}}
	defer func() { _ = c.Stop(context.Background()) }()
	startSleepTrio(t, c)
	_ = c.Healthy(context.Background(), "different") // also starts the host
	first := c.host
	if first == nil {
		t.Fatal("health did not start host")
	}
	if err := first.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	<-first.done
	deadline := time.Now().Add(5 * time.Second)
	for c.host == first && time.Now().Before(deadline) {
		_ = c.Healthy(context.Background(), "different")
		time.Sleep(50 * time.Millisecond)
	}
	if c.host == first {
		t.Fatal("activation health did not restart host")
	}
}

// A writer outside the process group can keep the supervisor's log pipe
// open even after the host has been killed and reaped. Hold a copy here
// instead of orphaning a detached helper to the test runner's PID 1.
func TestHostExitWithOpenLogWriter(t *testing.T) {
	for _, action := range []string{"stop", "restart"} {
		t.Run(action, func(t *testing.T) {
			dir := t.TempDir()
			logs, err := OpenSupervisorLog(filepath.Join(dir, SupervisorLogName), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer logs.Close()
			c := &ProcessController{RunDir: dir, Output: logs, active: "accepted",
				hostPlan: &hostPlan{path: "/bin/sleep", args: []string{"60"}}}
			defer func() { _ = c.Stop(context.Background()) }()
			if err := c.superviseHostLocked(); err != nil {
				t.Fatal(err)
			}
			host := c.host
			pid := host.cmd.Process.Pid
			writer, err := os.OpenFile(fmt.Sprintf("/proc/%d/fd/1", pid), os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer writer.Close()
			if action == "stop" {
				err := c.Stop(context.Background())
				assertProcessGone(t, pid)
				if err != nil || c.host != nil || c.Active() != "" {
					t.Fatalf("stop after host reap: %v, host=%p active=%q", err, c.host, c.Active())
				}
				return
			}
			if err := host.cmd.Process.Kill(); err != nil {
				t.Fatal(err)
			}
			select {
			case <-host.done:
			case <-time.After(StopKillGrace):
				assertProcessGone(t, pid)
				t.Fatal("host reaped but exit notification still waiting for log EOF")
			}
			var exit *exec.ExitError
			if !errors.As(host.err, &exit) || exit.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
				t.Fatalf("lost host exit status: %v", host.err)
			}
			c.hostRestart = time.Time{}
			if err := c.superviseHostLocked(); err != nil || c.host == host || c.host == nil {
				t.Fatalf("host replacement failed: %v", err)
			}
		})
	}
}

// The launcher and the host stop together, so four services that each use
// the whole SIGTERM grace still fit three stop slots.
func TestStopStopsTheHostAlongsideTheLauncher(t *testing.T) {
	if testing.Short() {
		t.Skip("waits out the stop grace")
	}
	c := &ProcessController{RunDir: t.TempDir(), active: "accepted"}
	ignoreTerm := []string{"-c", "trap '' TERM; exec sleep 60"}
	for _, role := range []string{roleRuntime, roleAgent} {
		if err := c.start("/bin/sleep", []string{"60"}, nil, role); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.start("/bin/sh", ignoreTerm, nil, roleLauncher); err != nil {
		t.Fatal(err)
	}
	host, err := c.spawn("/bin/sh", ignoreTerm, nil, roleHost)
	if err != nil {
		t.Fatal(err)
	}
	c.host = host
	time.Sleep(100 * time.Millisecond)
	started := time.Now()
	if err := c.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(started); elapsed > StopTermGrace+StopKillGrace+time.Second {
		t.Fatalf("stop took %s; the host was stopped after the launcher", elapsed)
	}
	assertProcessGone(t, host.cmd.Process.Pid)
}

func TestWithoutHostDropsOnlyTheHostExecutable(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	sleep, err := os.ReadFile("/bin/sleep")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, hostExecutable), sleep, 0o755); err != nil {
		t.Fatal(err)
	}
	c := &ProcessController{}
	host, err := c.spawn(filepath.Join(root, hostExecutable), []string{"60"}, nil, roleHost)
	if err != nil {
		t.Fatal(err)
	}
	service, err := c.spawn("/bin/sleep", []string{"60"}, nil, roleAgent)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		for _, p := range []*child{host, service} {
			_ = p.cmd.Process.Kill()
			<-p.done
		}
	}()
	got, err := withoutHost([]int{host.cmd.Process.Pid, service.cmd.Process.Pid}, root)
	if err != nil || len(got) != 1 || got[0] != service.cmd.Process.Pid {
		t.Fatalf("withoutHost = %v %v", got, err)
	}
	if got, err := withoutHost([]int{service.cmd.Process.Pid}, t.TempDir()); err != nil || len(got) != 1 {
		t.Fatalf("release without a host: %v %v", got, err)
	}
}

// A host that crashes at start backs off up to launcherRestartMax instead of
// restarting every one or two seconds.
func TestHostBackoffGrowsWhileItKeepsCrashing(t *testing.T) {
	c := &ProcessController{RunDir: t.TempDir(), active: "accepted"}
	defer func() { _ = c.Stop(context.Background()) }()
	startSleepTrio(t, c)
	publishLauncherReady(t, c, "accepted")
	c.hostPlan = &hostPlan{path: "/bin/true"}
	var delays []time.Duration
	deadline := time.Now().Add(9 * time.Second)
	for time.Now().Before(deadline) {
		before := c.host
		if err := c.RecoverAcceptedExits(context.Background(), Request{}, true); err != nil {
			t.Fatal(err)
		}
		if c.host != before && before != nil {
			delays = append(delays, c.hostDelay)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if len(delays) < 3 || delays[len(delays)-1] < 4*time.Second {
		t.Fatalf("delays after crashes %v, want growth past 2 s", delays)
	}
}

// A process left in the exited host's group is killed after the grace, so
// the host still restarts, and Stop does not wait on it.
func TestHostLeftoverInItsGroupDoesNotStallRestartOrStop(t *testing.T) {
	if testing.Short() {
		t.Skip("waits out the stop grace")
	}
	c := &ProcessController{RunDir: t.TempDir(), active: "accepted"}
	defer func() { _ = c.Stop(context.Background()) }()
	startSleepTrio(t, c)
	publishLauncherReady(t, c, "accepted")
	// The host leaves a child in its group that ignores SIGTERM, then exits.
	c.hostPlan = &hostPlan{path: "/bin/sh", args: []string{"-c", "(trap '' TERM; exec sleep 60) & sleep 0.2"}}
	if err := c.RecoverAcceptedExits(context.Background(), Request{}, true); err != nil || c.host == nil {
		t.Fatalf("host not started: %v", err)
	}
	first := c.host
	<-first.done
	c.hostPlan = &hostPlan{path: "/bin/sleep", args: []string{"60"}}
	deadline := time.Now().Add(StopTermGrace + StopKillGrace + 5*time.Second)
	for c.host == first && time.Now().Before(deadline) {
		_ = c.RecoverAcceptedExits(context.Background(), Request{}, true)
		time.Sleep(100 * time.Millisecond)
	}
	if c.host == first {
		t.Fatal("host never restarted past the leftover in its group")
	}
	if err := syscall.Kill(-first.cmd.Process.Pid, 0); err == nil {
		t.Fatal("leftover in the old host group survived")
	}
	// An exited host whose group still has a member does not block Stop.
	c.hostPlan = &hostPlan{path: "/bin/sh", args: []string{"-c", "(trap '' TERM; exec sleep 60) & sleep 0.2"}}
	_ = c.host.cmd.Process.Kill()
	<-c.host.done
	c.hostRestart = time.Time{}
	if err := c.RecoverAcceptedExits(context.Background(), Request{}, true); err != nil {
		t.Logf("tick: %v", err)
	}
	for c.host != nil && c.host.args[0] != "-c" && time.Now().Before(deadline.Add(10*time.Second)) {
		_ = c.RecoverAcceptedExits(context.Background(), Request{}, true)
		time.Sleep(100 * time.Millisecond)
	}
	leaving := c.host
	<-leaving.done
	started := time.Now()
	if err := c.Stop(context.Background()); err != nil {
		t.Fatalf("Stop with an exited host's leftover: %v", err)
	}
	if elapsed := time.Since(started); elapsed > StopTermGrace+StopKillGrace+2*time.Second {
		t.Fatalf("Stop took %s", elapsed)
	}
	if err := syscall.Kill(-leaving.cmd.Process.Pid, 0); err == nil {
		t.Fatal("Stop left the exited host's group alive")
	}
}

// A restarting host is reported by status, but it does not refuse uploads or
// activations the way a service-group fault does.
func TestServerReportsAHostFaultWithoutRefusingSoftwareRequests(t *testing.T) {
	release, _, archive := softwareFixture(t, "base")
	base := software.Compatibility{Board: "de10-nano", Architecture: "armv7", BaseContract: "base", Interfaces: map[string]string{"runtime": "1"}}
	store, err := software.New(filepath.Join(t.TempDir(), "store"), base)
	if err != nil {
		t.Fatal(err)
	}
	repo, err := OpenRepository(filepath.Join(t.TempDir(), "state"), release.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	controller := &ProcessController{active: release.ID}
	host, err := controller.spawn("/bin/true", nil, nil, roleHost)
	if err != nil {
		t.Fatal(err)
	}
	<-host.done
	controller.host = host
	server := &Server{Repository: repo, Store: store, Controller: controller}
	status, err := server.status()
	if err != nil || !strings.Contains(status.ServiceFault, "restarting the host") {
		t.Fatalf("status fault %q err %v", status.ServiceFault, err)
	}
	w := httptest.NewRecorder()
	server.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/v1/kit/software/releases", bytes.NewReader(archive)))
	if w.Code == http.StatusServiceUnavailable {
		t.Fatalf("a host fault refused an upload: %d %s", w.Code, w.Body.String())
	}
}

// A launcher reattaching to a live game must not present an idle frame or
// publish launcher readiness, and the supervisor must leave the game running.
func TestLauncherRestartDoesNotRequireReadyFrame(t *testing.T) {
	c := &ProcessController{RunDir: t.TempDir(), active: "accepted"}
	defer func() { _ = c.Stop(context.Background()) }()
	startSleepTrio(t, c)
	c.hostPlan = &hostPlan{path: "/bin/sleep", args: []string{"60"}}
	if err := c.RecoverAcceptedExits(context.Background(), Request{}, true); err != nil {
		t.Fatal(err)
	}
	firstHost := c.host
	oldLauncher := c.children[2]
	runtimePID, agentPID := c.children[0].cmd.Process.Pid, c.children[1].cmd.Process.Pid
	if err := oldLauncher.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	<-oldLauncher.done
	if err := c.RecoverAcceptedExits(context.Background(), Request{}, true); err != nil {
		t.Fatal(err)
	}
	launcher := c.children[2]
	if launcher == oldLauncher {
		t.Fatal("launcher was not restarted")
	}
	for i := 0; i < 3; i++ {
		if err := c.RecoverAcceptedExits(context.Background(), Request{}, true); err != nil {
			t.Fatal(err)
		}
	}
	if c.children[2] != launcher || c.host != firstHost || c.children[0].cmd.Process.Pid != runtimePID || c.children[1].cmd.Process.Pid != agentPID {
		t.Fatal("readiness-free restart replaced a running service")
	}
	if _, err := os.Stat(filepath.Join(c.RunDir, "launcher-ready.json")); !os.IsNotExist(err) {
		t.Fatalf("unexpected readiness marker: %v", err)
	}
}
