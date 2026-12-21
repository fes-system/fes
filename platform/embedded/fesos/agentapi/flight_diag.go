// SPDX-License-Identifier: GPL-3.0-or-later

package agentapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

const (
	// DefaultFlightRingCapacity bounds the in-memory flight diagnostic event ring.
	DefaultFlightRingCapacity = 2048
	// MaxFlightEventLimit bounds GET /v1/kit/debug/events limit queries.
	MaxFlightEventLimit = 10_000
	// FlightDiagnosticEvidence marks diagnostic snapshots as non-qualification evidence.
	FlightDiagnosticEvidence = "diagnostic"

	FlightLayerTarget = "target"

	FlightKindLeaseClaim     = "lease.claim"
	FlightKindLeaseRenew     = "lease.renew"
	FlightKindLeaseRelease   = "lease.release"
	FlightKindLeaseTakeover  = "lease.takeover"
	FlightKindMainStart      = "main.start"
	FlightKindFenceOwnership = "fence.ownership"
	FlightKindFenceHandoff   = "fence.handoff"
	FlightKindFenceRecovery  = "fence.recovery"

	maxFlightConsoleLogBytes = 64 << 10
)

// FlightEvent matches FogCast internal/flightdiag.Event on the wire.
type FlightEvent struct {
	TSUTC    string         `json:"ts_utc"`
	MonoMS   int64          `json:"mono_ms"`
	FlightID string         `json:"flight_id,omitempty"`
	LeaseGen string         `json:"lease_gen,omitempty"`
	RunID    string         `json:"run_id,omitempty"`
	Layer    string         `json:"layer"`
	Kind     string         `json:"kind"`
	Severity string         `json:"severity"`
	Detail   map[string]any `json:"detail"`
}

// FlightSnapshotRequest matches FogCast internal/flightdiag.SnapshotRequest on the wire.
type FlightSnapshotRequest struct {
	RunID    string `json:"run_id"`
	LeaseGen string `json:"lease_gen"`
	FlightID string `json:"flight_id,omitempty"`
}

// FlightPathEvidence matches FogCast internal/flightdiag.PathEvidence on the wire.
type FlightPathEvidence struct {
	Name      string `json:"name"`
	Path      string `json:"path"`
	State     string `json:"state"`
	Bytes     int64  `json:"bytes,omitempty"`
	SHA256    string `json:"sha256,omitempty"`
	Artifact  string `json:"artifact,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
	Mode      string `json:"mode,omitempty"`
	Error     string `json:"error,omitempty"`
}

// FlightSnapshotManifest matches FogCast internal/flightdiag.SnapshotManifest on the wire.
type FlightSnapshotManifest struct {
	EvidenceClass string               `json:"evidence_class"`
	CreatedUTC    string               `json:"created_utc"`
	RunID         string               `json:"run_id"`
	LeaseGen      string               `json:"lease_gen"`
	FlightID      string               `json:"flight_id,omitempty"`
	Events        []FlightEvent        `json:"events"`
	Paths         []FlightPathEvidence `json:"paths"`
}

// FlightSnapshotResult matches FogCast internal/flightdiag.SnapshotResult on the wire.
type FlightSnapshotResult struct {
	EvidenceClass string `json:"evidence_class"`
	CreatedUTC    string `json:"created_utc"`
	RunID         string `json:"run_id"`
	LeaseGen      string `json:"lease_gen"`
	FlightID      string `json:"flight_id,omitempty"`
	Directory     string `json:"directory"`
	Manifest      string `json:"manifest"`
	EventCount    int    `json:"event_count"`
	PathCount     int    `json:"path_count"`
}

// FlightSnapshotStore persists pre-reboot diagnostic snapshots without POSIX file APIs.
type FlightSnapshotStore interface {
	WriteSnapshot(ctx context.Context, relDir string, manifest []byte, artifacts map[string][]byte) (directory, manifestPath string, err error)
}

// FlightRecorderConfig configures a FlightRecorder.
type FlightRecorderConfig struct {
	Capacity    int
	Now         func() time.Time
	Store       FlightSnapshotStore
	ConsoleLog  ConsoleLogReader
	Diagnostics func() any
}

// FlightRecorder keeps a bounded in-memory diagnostic ring and writes pre-reboot snapshots.
type FlightRecorder struct {
	mu       sync.Mutex
	capacity int
	now      func() time.Time
	started  time.Time
	events   []FlightEvent

	store       FlightSnapshotStore
	consoleLog  ConsoleLogReader
	diagnostics func() any
}

// NewFlightRecorder constructs a FlightRecorder and appends an initial main.start event.
func NewFlightRecorder(cfg FlightRecorderConfig) *FlightRecorder {
	capN := cfg.Capacity
	if capN <= 0 {
		capN = DefaultFlightRingCapacity
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	r := &FlightRecorder{
		capacity:    capN,
		now:         nowFn,
		started:     time.Now(),
		store:       cfg.Store,
		consoleLog:  cfg.ConsoleLog,
		diagnostics: cfg.Diagnostics,
	}
	r.Append(FlightEvent{
		Layer:    FlightLayerTarget,
		Kind:     FlightKindMainStart,
		Severity: "ok",
		Detail:   map[string]any{"component": "tamago-agentapi"},
	})
	return r
}

func (r *FlightRecorder) setDiagnosticsFallback(fn func() any) {
	if r == nil || fn == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.diagnostics == nil {
		r.diagnostics = fn
	}
}

// Append records event in the bounded ring, cloning Detail and populating timestamps if unset.
func (r *FlightRecorder) Append(event FlightEvent) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if event.TSUTC == "" {
		event.TSUTC = r.now().UTC().Format(time.RFC3339Nano)
	}
	if event.MonoMS == 0 {
		event.MonoMS = time.Since(r.started).Milliseconds()
	}
	event.Detail = cloneFlightDetail(event.Detail)
	r.events = append(r.events, event)
	if len(r.events) > r.capacity {
		keep := r.events[len(r.events)-r.capacity:]
		r.events = append([]FlightEvent(nil), keep...)
	}
}

// Events returns the newest limit events in chronological order (non-nil slice).
// A zero or negative limit returns the full retained ring.
func (r *FlightRecorder) Events(limit int) []FlightEvent {
	if r == nil {
		return []FlightEvent{}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	start := 0
	if limit > 0 && limit < len(r.events) {
		start = len(r.events) - limit
	}
	out := make([]FlightEvent, len(r.events)-start)
	for i, ev := range r.events[start:] {
		out[i] = ev
		out[i].Detail = cloneFlightDetail(ev.Detail)
	}
	return out
}

// ValidateSnapshotRequest verifies run_id, lease_gen, and optional canonical UUID v4 flight_id.
func ValidateSnapshotRequest(req FlightSnapshotRequest) error {
	if !validFlightComponent(req.RunID) {
		return errors.New("run_id is required and must be a safe diagnostic identifier")
	}
	if !validFlightComponent(req.LeaseGen) {
		return errors.New("lease_gen is required and must be a safe diagnostic identifier")
	}
	if req.FlightID != "" && !validFlightUUIDv4(req.FlightID) {
		return errors.New("flight_id must be the canonical host UUID v4")
	}
	return nil
}

// SnapshotBeforeReboot captures retained events, console tail, and diagnostics into Store.
func (r *FlightRecorder) SnapshotBeforeReboot(ctx context.Context, req FlightSnapshotRequest) (FlightSnapshotResult, error) {
	if r == nil || r.store == nil {
		return FlightSnapshotResult{}, errors.New("diagnostic snapshot store is unavailable")
	}
	if err := ValidateSnapshotRequest(req); err != nil {
		return FlightSnapshotResult{}, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	created := r.now().UTC()
	events := r.Events(0)
	artifacts := make(map[string][]byte)
	var paths []FlightPathEvidence

	if r.consoleLog != nil {
		snap := r.consoleLog.Tail(maxFlightConsoleLogBytes)
		raw := snap.Data
		sum := sha256.Sum256(raw)
		artifact := "paths/console.log"
		artifacts[artifact] = raw
		paths = append(paths, FlightPathEvidence{
			Name:      "console_log",
			Path:      "console.log",
			State:     "copied",
			Bytes:     int64(len(raw)),
			SHA256:    hex.EncodeToString(sum[:]),
			Artifact:  artifact,
			Truncated: snap.Truncated,
		})
	} else {
		paths = append(paths, FlightPathEvidence{
			Name:  "console_log",
			Path:  "console.log",
			State: "missing",
		})
	}

	if r.diagnostics != nil {
		diagVal := r.diagnostics()
		raw, err := json.MarshalIndent(diagVal, "", "  ")
		if err != nil {
			paths = append(paths, FlightPathEvidence{
				Name:  "diagnostics",
				Path:  "diagnostics.json",
				State: "unreadable",
				Error: err.Error(),
			})
		} else {
			sum := sha256.Sum256(raw)
			artifact := "paths/diagnostics.json"
			artifacts[artifact] = raw
			paths = append(paths, FlightPathEvidence{
				Name:     "diagnostics",
				Path:     "diagnostics.json",
				State:    "copied",
				Bytes:    int64(len(raw)),
				SHA256:   hex.EncodeToString(sum[:]),
				Artifact: artifact,
			})
		}
	}

	manifest := FlightSnapshotManifest{
		EvidenceClass: FlightDiagnosticEvidence,
		CreatedUTC:    created.Format(time.RFC3339Nano),
		RunID:         req.RunID,
		LeaseGen:      req.LeaseGen,
		FlightID:      req.FlightID,
		Events:        events,
		Paths:         paths,
	}
	manifestBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return FlightSnapshotResult{}, fmt.Errorf("encode diagnostic manifest: %w", err)
	}
	manifestBytes = append(manifestBytes, '\n')
	relDir := fmt.Sprintf("%s-%s", created.Format("20060102T150405.000000000Z"), safeFlightComponent(req.RunID))
	directory, manifestPath, err := r.store.WriteSnapshot(ctx, relDir, manifestBytes, artifacts)
	if err != nil {
		return FlightSnapshotResult{}, err
	}
	return FlightSnapshotResult{
		EvidenceClass: FlightDiagnosticEvidence,
		CreatedUTC:    manifest.CreatedUTC,
		RunID:         req.RunID,
		LeaseGen:      req.LeaseGen,
		FlightID:      req.FlightID,
		Directory:     directory,
		Manifest:      manifestPath,
		EventCount:    len(events),
		PathCount:     len(paths),
	}, nil
}

func validFlightUUIDv4(value string) bool {
	parsed, err := uuid.Parse(value)
	return err == nil && parsed.Version() == uuid.Version(4) && parsed.String() == value
}

func validFlightComponent(value string) bool {
	if value == "" || len(value) > 256 || strings.TrimSpace(value) != value {
		return false
	}
	for _, ch := range value {
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || strings.ContainsRune("._-", ch) {
			continue
		}
		return false
	}
	return true
}

func safeFlightComponent(value string) string {
	if len(value) > 64 {
		value = value[:64]
	}
	if value == "" {
		return "run"
	}
	return value
}

func cloneFlightDetail(detail map[string]any) map[string]any {
	if len(detail) == 0 {
		return map[string]any{}
	}
	out := make(map[string]any, len(detail))
	for k, v := range detail {
		out[k] = v
	}
	return out
}
