package kitsoftware

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"
)

func (c *ProcessController) waitNamedServiceReady(
	ctx context.Context,
	service string,
	process *child,
	bundle string,
	session ServiceRestartSession,
	admission *UnixAdmission,
	siblings map[*child]ServiceProcessIdentity,
) error {
	budget := c.serviceRestartBudget
	if budget <= 0 {
		budget = groupRestartTimeout
	}
	stable := c.serviceRestartStable
	if stable <= 0 {
		stable = groupReadyStable
	}
	poll := c.serviceRestartPoll
	if poll <= 0 {
		poll = 250 * time.Millisecond
	}
	deadline := time.NewTimer(budget)
	defer deadline.Stop()
	var readySince time.Time
	var lastErr error
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			if lastErr != nil {
				return fmt.Errorf("functional readiness deadline expired: %w", lastErr)
			}
			return errors.New("functional readiness deadline expired")
		default:
		}
		if err := c.ensureNamedSiblingsAlive(siblings); err != nil {
			return err
		}
		select {
		case <-process.done:
			return fmt.Errorf("replacement %s exited before functional readiness", service)
		default:
		}
		identity, err := processIdentity(process)
		if err != nil {
			return fmt.Errorf("replacement process identity changed: %w", err)
		}
		if identity.ProcessGroupID != identity.PID {
			return errors.New("replacement is outside its supervisor-owned process group")
		}
		currentSession, err := c.readNamedRestartSession(ctx, admission, bundle)
		if err != nil {
			lastErr = err
			readySince = time.Time{}
		} else if currentSession != session {
			return fmt.Errorf("%w: runtime session or execution lease changed", errNamedRestartSuperseded)
		} else if err := authorizeNamedRestartSession(ServiceRestartRequest{Session: sessionExpectation(session)}, currentSession); err != nil {
			return fmt.Errorf("%w: %v", errNamedRestartSuperseded, err)
		} else {
			probeErr := c.probeNamedServiceReady(ctx, service, process, bundle, session)
			if probeErr != nil {
				lastErr = probeErr
				readySince = time.Time{}
			} else {
				confirmedIdentity, identityErr := processIdentity(process)
				if identityErr != nil || !sameProcessIdentity(identity, confirmedIdentity) {
					return errors.New("replacement process identity changed during readiness probe")
				}
				if readySince.IsZero() {
					readySince = time.Now()
				}
				if time.Since(readySince) >= stable {
					return nil
				}
			}
		}
		timer := time.NewTimer(poll)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-deadline.C:
			timer.Stop()
			if lastErr != nil {
				return fmt.Errorf("functional readiness deadline expired: %w", lastErr)
			}
			return errors.New("functional readiness deadline expired")
		case <-timer.C:
		}
	}
}

func sessionExpectation(session ServiceRestartSession) *DiagnosticSessionExpectation {
	if session.LeaseState != "held" {
		return nil
	}
	return &DiagnosticSessionExpectation{TargetID: session.TargetID, PackageID: session.PackageID, Generation: session.RuntimeGeneration}
}

func (c *ProcessController) probeNamedServiceReady(ctx context.Context, service string, process *child, bundle string, session ServiceRestartSession) error {
	switch service {
	case serviceFogCastKit:
		if c.serviceRestartHostProbe != nil {
			return c.serviceRestartHostProbe(ctx, session.TargetID)
		}
		return probeFogCastKitHealth(ctx, session)
	case serviceTenfoot:
		if c.serviceRestartLauncherProbe != nil {
			return c.serviceRestartLauncherProbe(ctx, process, bundle)
		}
		if session.LeaseState == "held" {
			return probeTenfootSessionReady(filepath.Join(c.RunDir, "launcher-ready.json.session"), process, bundle, session, time.Now())
		}
		return probeTenfootReady(filepath.Join(c.RunDir, "launcher-ready.json"), process, bundle)
	default:
		return errors.New("service is not allowlisted")
	}
}

type fogCastKitHealth struct {
	Ready  bool `json:"ready"`
	Target struct {
		Reachable  bool `json:"reachable"`
		Ready      bool `json:"ready"`
		Connection *struct {
			TargetID string `json:"target_id"`
			State    string `json:"state"`
		} `json:"connection"`
	} `json:"target"`
}

func probeFogCastKitHealth(ctx context.Context, session ServiceRestartSession) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1:8787/api/v1/health", nil)
	if err != nil {
		return err
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("host health API returned HTTP %d", response.StatusCode)
	}
	if err := validateFogCastKitHealth(response.Body, session); err != nil {
		return err
	}
	if session.LeaseState != "held" {
		return nil
	}
	request, err = http.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1:8787/api/v1/session", nil)
	if err != nil {
		return err
	}
	adopted, err := http.DefaultClient.Do(request)
	if err != nil {
		return err
	}
	defer adopted.Body.Close()
	if adopted.StatusCode != http.StatusOK {
		return fmt.Errorf("host session API returned HTTP %d", adopted.StatusCode)
	}
	return validateFogCastKitSession(adopted.Body, session)
}

func validateFogCastKitHealth(body io.Reader, session ServiceRestartSession) error {
	var health fogCastKitHealth
	decoder := json.NewDecoder(io.LimitReader(body, 64<<10))
	if err := decoder.Decode(&health); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return errors.New("host health API response has trailing data")
	}
	if !health.Ready || !health.Target.Reachable || health.Target.Connection == nil || health.Target.Connection.TargetID != session.TargetID {
		return errors.New("host health API did not confirm ready host and expected target")
	}
	if session.LeaseState == "held" {
		if health.Target.Connection.State != "active" {
			return errors.New("host target is not active during live diagnostic")
		}
	} else if !health.Target.Ready {
		return errors.New("host target is not ready for idle diagnostic")
	}
	return nil
}

// A reachable active target is insufficient: the replacement host must have
// adopted the same foreground, so its Stop controls bind to this generation.
func validateFogCastKitSession(body io.Reader, session ServiceRestartSession) error {
	var adopted struct {
		ID          string `json:"id"`
		State       string `json:"state"`
		TargetID    string `json:"target_id"`
		Target      string `json:"target"`
		CorePackage *struct {
			PackageID  string `json:"package_id"`
			Generation uint64 `json:"generation"`
		} `json:"core_package"`
	}
	decoder := json.NewDecoder(io.LimitReader(body, 64<<10))
	if err := decoder.Decode(&adopted); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return errors.New("host session API response has trailing data")
	}
	if adopted.ID == "" || adopted.State != "active" || adopted.Target == "" || adopted.TargetID != session.TargetID || adopted.CorePackage == nil || adopted.CorePackage.PackageID != session.PackageID || adopted.CorePackage.Generation != session.RuntimeGeneration {
		return errors.New("host did not adopt the expected live session")
	}
	return nil
}

func probeTenfootReady(path string, process *child, bundle string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || info.Size() > 4096 {
		return errors.New("Tenfoot readiness marker is not a private bounded file")
	}
	var ready struct {
		BundleID string `json:"bundle_id"`
		PID      int    `json:"pid"`
	}
	decoder := json.NewDecoder(io.LimitReader(file, 4097))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&ready); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return errors.New("Tenfoot readiness marker has trailing data")
	}
	if ready.BundleID != bundle || ready.PID != process.cmd.Process.Pid {
		return errors.New("Tenfoot frame acknowledgement does not identify replacement bundle and PID")
	}
	return nil
}

// A live diagnostic launcher must remain paused while the core owns HDMI.
// Require fresh host observation AND render-loop progress, without treating
// adoption as a frame acknowledgement or accepting it for software activation.
func probeTenfootSessionReady(path string, process *child, bundle string, session ServiceRestartSession, now time.Time) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || info.Size() > 4096 {
		return errors.New("Tenfoot session marker is not a private bounded file")
	}
	var ready struct {
		BundleID   string    `json:"bundle_id"`
		PID        int       `json:"pid"`
		SessionID  string    `json:"session_id"`
		TargetID   string    `json:"target_id"`
		PackageID  string    `json:"package_id"`
		Generation uint64    `json:"generation"`
		ObservedAt time.Time `json:"observed_at"`
		UpdatedAt  time.Time `json:"updated_at"`
	}
	decoder := json.NewDecoder(io.LimitReader(file, 4097))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&ready); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return errors.New("Tenfoot session marker has trailing data")
	}
	if ready.BundleID != bundle || ready.PID != process.cmd.Process.Pid || ready.SessionID == "" || ready.TargetID != session.TargetID || ready.PackageID != session.PackageID || ready.Generation != session.RuntimeGeneration {
		return errors.New("Tenfoot session adoption does not identify replacement and live session")
	}
	for _, stamp := range []time.Time{ready.ObservedAt, ready.UpdatedAt} {
		if stamp.IsZero() || stamp.After(now) || now.Sub(stamp) > 5*time.Second {
			return errors.New("Tenfoot session adoption is stale")
		}
	}
	return nil
}

// Match the agent's identity precedence: explicit TOML configuration wins;
// only an unconfigured agent uses the persisted generated identity. Diagnostics
// never create or rewrite either source.
func readNamedRestartTargetID(configPath, identityPath string) (string, error) {
	file, err := os.Open(configPath)
	if err != nil {
		return "", fmt.Errorf("read agent configuration: %w", err)
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, 65537))
	if err != nil || len(data) > 65536 {
		return "", errors.New("agent configuration is unreadable or oversized")
	}
	var config struct {
		TargetID string `toml:"target_id"`
	}
	if err := toml.Unmarshal(data, &config); err != nil {
		return "", errors.New("agent configuration is invalid TOML")
	}
	id := config.TargetID
	if id == "" {
		raw, err := os.ReadFile(identityPath)
		if err != nil {
			return "", fmt.Errorf("read persisted kit target identity: %w", err)
		}
		id = strings.TrimSuffix(string(raw), "\n")
	}
	if !namedRestartTargetIDPattern.MatchString(id) {
		return "", errors.New("kit target identity is invalid")
	}
	return id, nil
}

var namedRestartTargetIDPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
