package kitsoftware

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func processIdentity(process *child) (ServiceProcessIdentity, error) {
	if process == nil || process.cmd == nil || process.cmd.Process == nil || process.cmd.Process.Pid <= 1 {
		return ServiceProcessIdentity{}, errors.New("supervisor child handle is incomplete")
	}
	select {
	case <-process.done:
		return ServiceProcessIdentity{}, ErrProcessExited
	default:
	}
	pid := process.cmd.Process.Pid
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return ServiceProcessIdentity{}, err
	}
	close := strings.LastIndex(string(stat), ")")
	if close < 0 {
		return ServiceProcessIdentity{}, errors.New("invalid process stat")
	}
	fields := strings.Fields(string(stat)[close+1:])
	if len(fields) < 20 {
		return ServiceProcessIdentity{}, errors.New("short process stat")
	}
	group, err := strconv.Atoi(fields[2])
	if err != nil {
		return ServiceProcessIdentity{}, err
	}
	executablePath := fmt.Sprintf("/proc/%d/exe", pid)
	executable, err := os.Stat(executablePath)
	if err != nil {
		return ServiceProcessIdentity{}, err
	}
	expected, err := os.Stat(process.path)
	if err != nil {
		return ServiceProcessIdentity{}, err
	}
	if !os.SameFile(executable, expected) {
		return ServiceProcessIdentity{}, errors.New("supervised executable differs from selected bundle")
	}
	statIdentity, ok := executable.Sys().(*syscall.Stat_t)
	if !ok {
		return ServiceProcessIdentity{}, errors.New("executable identity metadata unavailable")
	}
	startTime := fields[19]
	if startTime == "" {
		return ServiceProcessIdentity{}, errors.New("process start time is unavailable")
	}
	link, err := os.Readlink(executablePath)
	if err != nil {
		return ServiceProcessIdentity{}, err
	}
	return ServiceProcessIdentity{
		Role: process.role, PID: pid, StartTime: startTime, ProcessGroupID: group,
		Executable: link, ExecutableDevice: uint64(statIdentity.Dev), ExecutableInode: statIdentity.Ino,
		LifetimeMS: time.Since(process.started).Milliseconds(),
	}, nil
}

func sameProcessIdentity(left, right ServiceProcessIdentity) bool {
	return left.Role == right.Role && left.PID == right.PID && left.StartTime == right.StartTime &&
		left.ProcessGroupID == right.ProcessGroupID && left.ExecutableDevice == right.ExecutableDevice &&
		left.ExecutableInode == right.ExecutableInode
}

func (c *ProcessController) captureNamedSiblings(service string) (map[*child]ServiceProcessIdentity, error) {
	siblings := make(map[*child]ServiceProcessIdentity, 3)
	for _, process := range c.children {
		if service == serviceTenfoot && process.role == roleLauncher {
			continue
		}
		identity, err := processIdentity(process)
		if err != nil {
			return nil, fmt.Errorf("supervised sibling %s identity is unavailable: %w", process.role, err)
		}
		siblings[process] = identity
	}
	if service == serviceTenfoot {
		identity, err := processIdentity(c.host)
		if err != nil {
			return nil, fmt.Errorf("supervised sibling host identity is unavailable: %w", err)
		}
		siblings[c.host] = identity
	}
	if len(siblings) != 3 {
		return nil, errors.New("supervised sibling set is incomplete")
	}
	return siblings, nil
}

func (c *ProcessController) ensureNamedSiblingsAlive(expected map[*child]ServiceProcessIdentity) error {
	for index, process := range c.children {
		if index > 1 {
			break
		}
		select {
		case <-process.done:
			return fmt.Errorf("%w: %s exited during request", errNamedRestartSuperseded, process.role)
		default:
		}
	}
	if c.pendingGroup != "" {
		return fmt.Errorf("%w: service-group recovery took ownership", errNamedRestartSuperseded)
	}
	if expected == nil {
		return nil
	}
	for process, original := range expected {
		current, err := processIdentity(process)
		if err != nil || !sameProcessIdentity(original, current) {
			return fmt.Errorf("%w: supervised sibling %s identity changed", errNamedRestartSuperseded, original.Role)
		}
	}
	return nil
}

func (c *ProcessController) readNamedRestartSession(ctx context.Context, admission *UnixAdmission, bundle string) (ServiceRestartSession, error) {
	var result ServiceRestartSession
	if len(c.children) != 3 || c.children[0].role != roleRuntime || c.children[1].role != roleAgent {
		return result, errors.New("runtime and agent service processes are unavailable")
	}
	runtime := c.children[0]
	var native nativeStatus
	var err error
	if c.serviceRestartRuntimeProbe != nil {
		native, err = c.serviceRestartRuntimeProbe(ctx, runtime)
	} else {
		identity, identityErr := processIdentity(runtime)
		if identityErr != nil {
			return result, identityErr
		}
		native, err = readNativeStatus(ctx, "/run/mister-runtime.sock", runtime.cmd.Process.Pid, identity.StartTime, runtime.path)
	}
	if err != nil {
		return result, err
	}
	if !native.OK || native.State == "" || native.Execution == "" {
		return result, errors.New("native runtime did not report a positive status")
	}
	activePackageID := ""
	if len(native.ActivePackage) != 0 && string(native.ActivePackage) != "null" {
		var active struct {
			PackageID string `json:"package_id"`
		}
		if err := json.Unmarshal(native.ActivePackage, &active); err != nil {
			return result, errors.New("runtime active package status is malformed")
		}
		activePackageID = active.PackageID
	}
	configPath := c.AgentConfig
	if configPath == "" {
		configPath = AgentConfigPath
	}
	targetIDPath := c.serviceRestartTargetIDPath
	if targetIDPath == "" {
		targetIDPath = "/media/fat/fogcast/target-id"
	}
	targetID, err := readNamedRestartTargetID(configPath, targetIDPath)
	if err != nil {
		return result, err
	}
	admissionStatus, err := admission.Status(ctx)
	if err != nil {
		return result, err
	}
	if admissionStatus.BundleID != bundle {
		return result, errors.New("admission bundle differs from active selected bundle")
	}
	result = ServiceRestartSession{
		TargetID: targetID, State: native.State, Execution: native.Execution,
		PackageID: activePackageID, LeaseState: admissionStatus.ExecutionLease.State,
		LeaseGeneration: admissionStatus.ExecutionLease.Generation,
		LeaseOwner:      admissionStatus.ExecutionLease.Owner, LeasePurpose: admissionStatus.ExecutionLease.Purpose,
		MaintenanceState: admissionStatus.Maintenance.State, RawIdleReady: admissionStatus.RawIdleReady,
		UpdateBlocked: admissionStatus.UpdateBlocked, SoftwareBundleID: admissionStatus.BundleID,
	}
	if native.Core != nil {
		result.Core = *native.Core
	}
	if native.Generation != nil {
		result.RuntimeGeneration = *native.Generation
	}
	return result, nil
}

func authorizeNamedRestartSession(request ServiceRestartRequest, session ServiceRestartSession) error {
	if session.MaintenanceState != "none" {
		return errors.New("kit maintenance reservation is active or unavailable")
	}
	if session.UpdateBlocked {
		return errors.New("appliance update blocks named-service restart")
	}
	if request.Session == nil {
		if session.State != "idle" || session.Execution != "none" || session.LeaseState != "free" || !session.RawIdleReady {
			return errors.New("active or uncertain session requires the exact Pong diagnostic signature")
		}
		return nil
	}
	expected := request.Session
	if expected.TargetID != DiagnosticPongTargetID || expected.PackageID != DiagnosticPongPackageID || expected.Generation == 0 {
		return errors.New("live-session restart requires the exact diagnostic target, Pong package and runtime generation")
	}
	if session.TargetID != expected.TargetID || session.PackageID != expected.PackageID || session.RuntimeGeneration != expected.Generation ||
		session.Core != "fes.pong" || session.State != "running_development" || session.Execution != "development" {
		return errors.New("runtime session does not match the exact diagnostic Pong target/package/session")
	}
	if session.LeaseState != "held" || session.LeaseGeneration == "" || session.LeaseOwner == "" || session.LeasePurpose == "" {
		return errors.New("diagnostic runtime session has no stable held execution lease")
	}
	return nil
}
