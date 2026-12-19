// SPDX-License-Identifier: GPL-3.0-or-later

package agentapi

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/fes-system/fes/sources/software/kitlease"
	"github.com/fes-system/fes/sources/software/targethttp"
)

// KitLeaseHeader carries the opaque lease token on guarded mutating HTTP routes.
const KitLeaseHeader = "X-FogCast-Kit-Lease"

var (
	// ErrKitLeaseBusy indicates the kit is held, revoking, or in maintenance.
	ErrKitLeaseBusy = errors.New("kit is owned or recovery is running")
	// ErrKitLeaseRequired indicates a missing, expired, or superseded lease token.
	ErrKitLeaseRequired = errors.New("kit lease is missing, expired or superseded")
	// ErrKitLeaseInvalid indicates a malformed lease or maintenance request.
	ErrKitLeaseInvalid = errors.New("invalid kit lease request")
	// ErrKitLeaseBlocked indicates cleanup failed or the manager is shutting down.
	ErrKitLeaseBlocked = errors.New("kit cleanup failed or agent is shutting down")
)

// KitLeaseManagerConfig configures a KitLeaseManager.
type KitLeaseManagerConfig struct {
	TTL            time.Duration
	CleanupTimeout time.Duration
	BootID         string
	Now            func() time.Time
	Base           targethttp.KitLeaseProvider
	Cleanup        func(context.Context) error
	Events         *FlightRecorder
}

type maintenanceRecord struct {
	status     kitlease.MaintenanceStatus
	token      string
	startToken string
}

// KitLeaseManager owns exclusive session and maintenance admission on TamaGo,
// matching the wire contract of FogCast internal/kitlease.
//
// TTL expiry is tracked strictly using Go's monotonic clock (time.Now()) so
// SNTP wall-clock steps cannot prematurely expire or extend grants.
type KitLeaseManager struct {
	mu             sync.Mutex
	ttl            time.Duration
	cleanupTimeout time.Duration
	bootID         string
	now            func() time.Time
	base           targethttp.KitLeaseProvider
	cleanup        func(context.Context) error
	events         *FlightRecorder

	status       kitlease.Status
	expiryMono   time.Time
	claim        kitlease.ClaimRequest
	token        string
	leaseContext context.Context
	cancel       context.CancelFunc
	timer        *time.Timer
	refs         int
	drained      chan struct{}
	pending      *kitlease.TakeoverRequest
	pendingReady string
	takeover     *kitlease.TakeoverRequest
	retired      map[string]bool
	finished     chan struct{}
	closed       bool
	maintenance  *maintenanceRecord
}

// NewKitLeaseManager creates a KitLeaseManager initialized in the "free" state.
func NewKitLeaseManager(cfg KitLeaseManagerConfig) *KitLeaseManager {
	ttl := cfg.TTL
	if ttl <= 0 {
		ttl = 90 * time.Second
	}
	cleanupTimeout := cfg.CleanupTimeout
	if cleanupTimeout <= 0 {
		cleanupTimeout = 30 * time.Second
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &KitLeaseManager{
		ttl:            ttl,
		cleanupTimeout: cleanupTimeout,
		bootID:         cfg.BootID,
		now:            nowFn,
		base:           cfg.Base,
		cleanup:        cfg.Cleanup,
		events:         cfg.Events,
		retired:        make(map[string]bool),
		status: kitlease.Status{
			State:           "free",
			Generation:      leaseSecret(),
			TargetReachable: true,
			TargetReady:     true,
		},
	}
}

func leaseSecret() string {
	var b [32]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func validLeaseLabel(s string) bool {
	return len(s) > 0 && len(s) <= 160 && strings.TrimSpace(s) == s && !strings.ContainsFunc(s, unicode.IsControl)
}

func validHexIdentity(s string, wantLen int) bool {
	if len(s) != wantLen {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func validClaimRequest(r kitlease.ClaimRequest) bool {
	if !validLeaseLabel(r.Owner) || !validLeaseLabel(r.Purpose) || len(r.RequestID) < 32 || len(r.RequestID) > 128 {
		return false
	}
	_, err := hex.DecodeString(r.RequestID)
	return err == nil
}

func leaseCredentialMatch(a, b string) bool {
	return a != "" && b != "" && subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// Status returns the current lease status merged with any Base hardware observer.
func (m *KitLeaseManager) Status() kitlease.Status {
	var baseStatus *kitlease.Status
	if m.base != nil {
		bs := m.base.Status()
		baseStatus = &bs
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.expireLocked()
	return m.snapshotWithBaseLocked(baseStatus)
}

func (m *KitLeaseManager) snapshotWithBaseLocked(baseStatus *kitlease.Status) kitlease.Status {
	if m.status.State == "free" && baseStatus != nil {
		if baseStatus.State != "" && baseStatus.State != "free" {
			out := *baseStatus
			out.TargetReachable = true
			if out.Generation == "" {
				out.Generation = m.status.Generation
			}
			return out
		}
		out := *baseStatus
		out.State = "free"
		out.Generation = m.status.Generation
		out.TargetReachable = true
		return out
	}
	s := m.status
	s.TargetReachable = true
	if baseStatus != nil {
		if s.State == "held" {
			s.TargetReady = baseStatus.TargetReady
		} else {
			s.TargetReady = false
		}
	} else {
		s.TargetReady = s.State == "free" || s.State == "held"
	}
	if s.State == "held" {
		rem := time.Until(m.expiryMono).Milliseconds()
		if rem < 1 {
			rem = 1
		}
		s.ExpiresInMS = rem
	} else {
		s.ExpiresInMS = 0
		s.ExpiresAt = time.Time{}
	}
	return s
}

func (m *KitLeaseManager) expireLocked() {
	if m.status.State == "held" && !time.Now().Before(m.expiryMono) {
		m.revokeLocked("lease expired")
	}
}

func (m *KitLeaseManager) renewLocked() {
	m.expiryMono = time.Now().Add(m.ttl)
	m.status.ExpiresAt = m.now().UTC().Add(m.ttl)
	if m.timer != nil {
		m.timer.Stop()
	}
	generation := m.status.Generation
	m.timer = time.AfterFunc(m.ttl, func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.status.Generation == generation {
			m.expireLocked()
		}
	})
}

func (m *KitLeaseManager) grantLocked(r kitlease.ClaimRequest) kitlease.Grant {
	m.claim = r
	m.token = leaseSecret()
	m.takeover = nil
	m.status = kitlease.Status{
		State:           "held",
		Generation:      leaseSecret(),
		Owner:           r.Owner,
		Purpose:         r.Purpose,
		TargetReachable: true,
		TargetReady:     true,
	}
	m.leaseContext, m.cancel = context.WithCancel(context.Background())
	m.renewLocked()
	return kitlease.Grant{Status: m.snapshotWithBaseLocked(nil), Token: m.token}
}

func (m *KitLeaseManager) recordLocked(kind, severity string, detail map[string]any) {
	if m.events == nil {
		return
	}
	m.events.Append(FlightEvent{
		LeaseGen: m.status.Generation,
		Layer:    FlightLayerTarget,
		Kind:     kind,
		Severity: severity,
		Detail:   detail,
	})
}

// Claim grants an exclusive lease when the kit is free.
func (m *KitLeaseManager) Claim(r kitlease.ClaimRequest) (kitlease.Grant, error) {
	if !validClaimRequest(r) {
		return kitlease.Grant{}, ErrKitLeaseInvalid
	}
	var baseStatus *kitlease.Status
	if m.base != nil {
		bs := m.base.Status()
		baseStatus = &bs
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.expireLocked()
	if m.closed {
		return kitlease.Grant{}, ErrKitLeaseBlocked
	}
	if m.retired[r.RequestID] {
		return kitlease.Grant{}, ErrKitLeaseRequired
	}
	if m.claim.RequestID == r.RequestID && m.claim != r {
		return kitlease.Grant{}, ErrKitLeaseInvalid
	}
	if m.status.State == "held" && m.claim == r {
		return kitlease.Grant{Status: m.snapshotWithBaseLocked(baseStatus), Token: m.token}, nil
	}
	if m.status.State == "blocked" {
		return kitlease.Grant{}, ErrKitLeaseBlocked
	}
	if m.status.State != "free" {
		return kitlease.Grant{}, ErrKitLeaseBusy
	}
	if baseStatus != nil && baseStatus.State != "" && baseStatus.State != "free" {
		if baseStatus.State == "recovery-required" || baseStatus.State == "blocked" {
			return kitlease.Grant{}, ErrKitLeaseBlocked
		}
		return kitlease.Grant{}, ErrKitLeaseBusy
	}
	m.pending = nil
	m.pendingReady = ""
	grant := m.grantLocked(r)
	grant.Status = m.snapshotWithBaseLocked(baseStatus)
	m.recordLocked(FlightKindLeaseClaim, "ok", map[string]any{
		"owner": r.Owner, "purpose": r.Purpose, "request_id": r.RequestID,
	})
	return grant, nil
}

// Renew extends the active lease matching token.
func (m *KitLeaseManager) Renew(token string) (kitlease.Grant, error) {
	var baseStatus *kitlease.Status
	if m.base != nil {
		bs := m.base.Status()
		baseStatus = &bs
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.expireLocked()
	if m.closed || m.status.State != "held" || !leaseCredentialMatch(token, m.token) {
		return kitlease.Grant{}, ErrKitLeaseRequired
	}
	m.renewLocked()
	m.recordLocked(FlightKindLeaseRenew, "ok", map[string]any{"owner": m.claim.Owner})
	return kitlease.Grant{Status: m.snapshotWithBaseLocked(baseStatus), Token: m.token}, nil
}

// Release revokes the active lease matching token and starts cleanup.
func (m *KitLeaseManager) Release(token string) (kitlease.Status, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.expireLocked()
	if m.closed || !leaseCredentialMatch(token, m.token) || (m.status.State != "held" && m.status.State != "revoking") {
		return m.snapshotWithBaseLocked(nil), ErrKitLeaseRequired
	}
	if m.status.State == "held" {
		m.recordLocked(FlightKindLeaseRelease, "ok", map[string]any{"owner": m.claim.Owner})
		m.revokeLocked("owner released lease")
	}
	return m.snapshotWithBaseLocked(nil), nil
}

// Takeover revokes an existing holder matching ExpectedGeneration, returning ErrKitLeaseBusy
// until cleanup settles; retrying with the same TakeoverRequest then grants ownership.
func (m *KitLeaseManager) Takeover(r kitlease.TakeoverRequest) (kitlease.Grant, error) {
	if !validClaimRequest(r.ClaimRequest) || !validLeaseLabel(r.Reason) || r.ExpectedGeneration == "" {
		return kitlease.Grant{}, ErrKitLeaseInvalid
	}
	var baseStatus *kitlease.Status
	if m.base != nil {
		bs := m.base.Status()
		baseStatus = &bs
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.expireLocked()
	if m.closed {
		return kitlease.Grant{}, ErrKitLeaseBlocked
	}
	if m.maintenanceActiveLocked() {
		return kitlease.Grant{}, ErrKitLeaseBusy
	}
	if m.retired[r.RequestID] {
		return kitlease.Grant{}, ErrKitLeaseRequired
	}
	if m.takeover != nil && m.takeover.RequestID == r.RequestID {
		if *m.takeover != r {
			return kitlease.Grant{}, ErrKitLeaseInvalid
		}
		if m.status.State == "held" {
			return kitlease.Grant{Status: m.snapshotWithBaseLocked(baseStatus), Token: m.token}, nil
		}
	}
	if m.pending != nil && m.pending.RequestID == r.RequestID {
		if *m.pending != r {
			return kitlease.Grant{}, ErrKitLeaseInvalid
		}
		if m.status.State == "free" && m.pendingReady == m.status.Generation {
			g := m.grantLocked(r.ClaimRequest)
			g.Status = m.snapshotWithBaseLocked(baseStatus)
			cp := r
			m.takeover = &cp
			m.pending = nil
			m.pendingReady = ""
			m.recordLocked(FlightKindLeaseTakeover, "ok", map[string]any{
				"owner": r.Owner, "purpose": r.Purpose, "reason": r.Reason,
			})
			return g, nil
		}
		if m.status.State == "revoking" {
			return kitlease.Grant{}, ErrKitLeaseBusy
		}
	}
	current := m.snapshotWithBaseLocked(baseStatus)
	if current.Generation != r.ExpectedGeneration {
		return kitlease.Grant{}, ErrKitLeaseRequired
	}
	if m.status.State == "revoking" {
		return kitlease.Grant{}, ErrKitLeaseBusy
	}
	if m.status.State == "blocked" {
		return kitlease.Grant{}, ErrKitLeaseBlocked
	}
	if current.State == "free" {
		g := m.grantLocked(r.ClaimRequest)
		g.Status = m.snapshotWithBaseLocked(baseStatus)
		cp := r
		m.takeover = &cp
		m.recordLocked(FlightKindLeaseTakeover, "ok", map[string]any{
			"owner": r.Owner, "purpose": r.Purpose, "reason": r.Reason,
		})
		return g, nil
	}
	if m.claim.RequestID == r.RequestID {
		return kitlease.Grant{}, ErrKitLeaseInvalid
	}
	cp := r
	m.pending = &cp
	m.pendingReady = ""
	m.recordLocked(FlightKindLeaseTakeover, "warn", map[string]any{
		"owner": r.Owner, "purpose": r.Purpose, "reason": r.Reason, "state": "pending",
	})
	m.revokeLocked("operator takeover: " + r.Reason)
	return kitlease.Grant{}, ErrKitLeaseBusy
}

// Settled waits until any in-flight revocation or maintenance cleanup finishes.
func (m *KitLeaseManager) Settled(ctx context.Context) (kitlease.Status, error) {
	if m == nil {
		return kitlease.Status{}, ErrKitLeaseRequired
	}
	if ctx == nil {
		ctx = context.Background()
	}
	for {
		m.mu.Lock()
		if m.status.State != "revoking" && (m.maintenance == nil || (m.maintenance.status.State != "preparing" && m.maintenance.status.State != "finishing")) {
			st := m.snapshotWithBaseLocked(nil)
			m.mu.Unlock()
			return st, nil
		}
		finished := m.finished
		m.mu.Unlock()
		if finished == nil {
			return kitlease.Status{}, ErrKitLeaseRequired
		}
		select {
		case <-ctx.Done():
			return kitlease.Status{}, ctx.Err()
		case <-finished:
		}
	}
}

// Admit gates a mutating HTTP route.
//
// When token is empty and no lease or maintenance reservation is active,
// Admit permits the request (returning nil context) so existing unleased
// direct Bearer callers keep working. A non-empty token must always match an
// active held lease.
func (m *KitLeaseManager) Admit(token string) (context.Context, func(), error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.expireLocked()
	if m.closed || m.status.State == "blocked" {
		return nil, nil, ErrKitLeaseBlocked
	}
	if token == "" {
		if m.status.State == "free" && !m.maintenanceActiveLocked() {
			return nil, func() {}, nil
		}
		return nil, nil, ErrKitLeaseRequired
	}
	if m.status.State != "held" || !leaseCredentialMatch(token, m.token) {
		return nil, nil, ErrKitLeaseRequired
	}
	if m.refs == 0 {
		m.drained = make(chan struct{})
	}
	m.refs++
	var once sync.Once
	done := func() {
		once.Do(func() {
			m.mu.Lock()
			defer m.mu.Unlock()
			m.refs--
			if m.refs == 0 && m.drained != nil {
				close(m.drained)
			}
		})
	}
	return m.leaseContext, done, nil
}

func (m *KitLeaseManager) revokeLocked(reason string) {
	if m.status.State == "revoking" {
		return
	}
	m.status.State = "revoking"
	m.status.Reason = reason
	m.recordLocked(FlightKindFenceOwnership, "warn", map[string]any{"reason": reason})
	if m.timer != nil {
		m.timer.Stop()
		m.timer = nil
	}
	if m.cancel != nil {
		m.cancel()
		m.cancel = nil
	}
	drained := m.drained
	if m.refs == 0 {
		drained = make(chan struct{})
		close(drained)
	}
	m.finished = make(chan struct{})
	finished := m.finished
	cleanupTimeout := m.cleanupTimeout
	go func() {
		defer close(finished)
		<-drained
		var err error
		if m.cleanup != nil {
			ctx, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
			err = m.cleanup(ctx)
			cancel()
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.closed || err != nil {
			m.status.State = "blocked"
			m.status.Reason = "kit cleanup failed or agent shutting down; operator recovery required"
			return
		}
		if m.claim.RequestID != "" {
			m.retired[m.claim.RequestID] = true
		}
		m.claim = kitlease.ClaimRequest{}
		m.token = ""
		m.takeover = nil
		m.status = kitlease.Status{
			State:           "free",
			Generation:      leaseSecret(),
			TargetReachable: true,
			TargetReady:     true,
		}
		m.recordLocked(FlightKindFenceHandoff, "ok", map[string]any{"reason": reason})
		if m.pending != nil {
			m.pendingReady = m.status.Generation
		}
	}()
}

// MaintenanceStatus returns the current maintenance reservation state ("none" when idle).
func (m *KitLeaseManager) MaintenanceStatus() (kitlease.MaintenanceStatus, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.maintenance == nil || m.maintenance.status.State == "completed" {
		return kitlease.MaintenanceStatus{State: "none"}, nil
	}
	s := m.maintenance.status
	if m.status.State == "revoking" && s.State != "completed" {
		s.State = "preparing"
	}
	return s, nil
}

func (m *KitLeaseManager) maintenanceActiveLocked() bool {
	return m.maintenance != nil && m.maintenance.status.State != "completed"
}

func (m *KitLeaseManager) maintenanceAdmissionLocked() {
	r := m.maintenance
	state := "maintenance"
	if r.status.State == "blocked" {
		state = "recovery-required"
	}
	m.status = kitlease.Status{
		State:           state,
		Generation:      r.status.Generation,
		Owner:           r.status.Owner,
		Purpose:         r.status.Purpose,
		Reason:          r.status.Reason,
		TargetReachable: true,
	}
}

// StartMaintenance exchanges an owned execution grant for an exclusive maintenance reservation.
func (m *KitLeaseManager) StartMaintenance(token string, r kitlease.MaintenanceStartRequest) (kitlease.MaintenanceGrant, error) {
	if !validClaimRequest(kitlease.ClaimRequest{RequestID: r.RequestID, Owner: "maintenance", Purpose: r.Purpose}) || !validHexIdentity(r.RequestID, len(r.RequestID)) {
		return kitlease.MaintenanceGrant{}, ErrKitLeaseInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.expireLocked()
	if m.closed {
		return kitlease.MaintenanceGrant{}, ErrKitLeaseBlocked
	}
	if m.maintenance != nil && m.maintenance.status.OperationID == r.RequestID {
		if m.maintenance.status.Purpose != r.Purpose {
			return kitlease.MaintenanceGrant{}, ErrKitLeaseInvalid
		}
		if m.maintenance.status.State == "completed" || (!leaseCredentialMatch(token, m.maintenance.startToken) && !leaseCredentialMatch(token, m.maintenance.token)) {
			return kitlease.MaintenanceGrant{}, ErrKitLeaseRequired
		}
		return kitlease.MaintenanceGrant{Status: m.maintenance.status, Token: m.maintenance.token}, nil
	}
	if m.maintenanceActiveLocked() {
		return kitlease.MaintenanceGrant{}, ErrKitLeaseBusy
	}
	if m.status.State != "held" || !leaseCredentialMatch(token, m.token) {
		return kitlease.MaintenanceGrant{}, ErrKitLeaseRequired
	}
	if m.claim.Owner == kitlease.HostlessOwner {
		return kitlease.MaintenanceGrant{}, ErrKitLeaseRequired
	}
	rec := &maintenanceRecord{
		status: kitlease.MaintenanceStatus{
			State:       "preparing",
			OperationID: r.RequestID,
			Generation:  leaseSecret(),
			Owner:       m.claim.Owner,
			Purpose:     r.Purpose,
			BootID:      m.bootID,
		},
		token:      leaseSecret(),
		startToken: token,
	}
	m.maintenance = rec
	if m.timer != nil {
		m.timer.Stop()
		m.timer = nil
	}
	if m.cancel != nil {
		m.cancel()
		m.cancel = nil
	}
	m.retired[m.claim.RequestID] = true
	m.pending = nil
	m.pendingReady = ""
	m.takeover = nil
	m.maintenanceAdmissionLocked()
	m.runMaintenanceCleanupLocked(false)
	return kitlease.MaintenanceGrant{Status: rec.status, Token: rec.token}, nil
}

// EndMaintenance completes an active maintenance reservation and returns the kit to "free".
func (m *KitLeaseManager) EndMaintenance(token string, r kitlease.MaintenanceEndRequest) (kitlease.MaintenanceStatus, error) {
	if !validHexIdentity(r.ExpectedGeneration, 64) || !validClaimRequest(kitlease.ClaimRequest{RequestID: r.OperationID, Owner: "maintenance", Purpose: "finish"}) || !validHexIdentity(r.OperationID, len(r.OperationID)) {
		return kitlease.MaintenanceStatus{}, ErrKitLeaseInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return kitlease.MaintenanceStatus{}, ErrKitLeaseBlocked
	}
	rec := m.maintenance
	if rec == nil || rec.status.OperationID != r.OperationID || rec.status.Generation != r.ExpectedGeneration || !leaseCredentialMatch(token, rec.token) {
		return kitlease.MaintenanceStatus{}, ErrKitLeaseRequired
	}
	if rec.status.State == "completed" {
		s := rec.status
		s.State = "none"
		return s, nil
	}
	if rec.status.State == "finishing" {
		return rec.status, nil
	}
	if m.status.State == "revoking" || rec.status.State == "preparing" {
		return rec.status, ErrKitLeaseBusy
	}
	rec.status.State = "finishing"
	rec.status.Reason = ""
	m.maintenanceAdmissionLocked()
	m.runMaintenanceCleanupLocked(true)
	return rec.status, nil
}

// ResumeMaintenance rechecks cleanup after a blocked maintenance state.
func (m *KitLeaseManager) ResumeMaintenance(token string, r kitlease.MaintenanceResumeRequest) (kitlease.MaintenanceStatus, error) {
	if !validHexIdentity(r.ExpectedGeneration, 64) || !validClaimRequest(kitlease.ClaimRequest{RequestID: r.OperationID, Owner: "maintenance", Purpose: "resume"}) || !validHexIdentity(r.OperationID, len(r.OperationID)) {
		return kitlease.MaintenanceStatus{}, ErrKitLeaseInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return kitlease.MaintenanceStatus{}, ErrKitLeaseBlocked
	}
	rec := m.maintenance
	if rec == nil || rec.status.OperationID != r.OperationID || rec.status.Generation != r.ExpectedGeneration || rec.status.State == "completed" || !leaseCredentialMatch(token, rec.token) {
		return kitlease.MaintenanceStatus{}, ErrKitLeaseRequired
	}
	if m.status.State == "revoking" || rec.status.State == "finishing" {
		return rec.status, ErrKitLeaseBusy
	}
	if rec.status.State == "ready" || rec.status.State == "preparing" {
		return rec.status, nil
	}
	rec.status.State = "preparing"
	rec.status.Reason = ""
	m.maintenanceAdmissionLocked()
	m.runMaintenanceCleanupLocked(false)
	return rec.status, nil
}

// BlockMaintenance transitions a ready maintenance reservation to blocked/recovery-required.
func (m *KitLeaseManager) BlockMaintenance(token string, r kitlease.MaintenanceEndRequest, reason string) (kitlease.MaintenanceStatus, error) {
	if !validHexIdentity(r.ExpectedGeneration, 64) || !validClaimRequest(kitlease.ClaimRequest{RequestID: r.OperationID, Owner: "maintenance", Purpose: "block"}) || !validHexIdentity(r.OperationID, len(r.OperationID)) {
		return kitlease.MaintenanceStatus{}, ErrKitLeaseInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return kitlease.MaintenanceStatus{}, ErrKitLeaseBlocked
	}
	rec := m.maintenance
	if rec == nil || rec.status.OperationID != r.OperationID || rec.status.Generation != r.ExpectedGeneration || rec.status.State == "completed" || !leaseCredentialMatch(token, rec.token) {
		return kitlease.MaintenanceStatus{}, ErrKitLeaseRequired
	}
	if m.status.State == "revoking" || rec.status.State == "preparing" || rec.status.State == "finishing" {
		return rec.status, ErrKitLeaseBusy
	}
	if reason == "" {
		reason = "software activation failed; explicit recovery required"
	}
	rec.status.State = "blocked"
	rec.status.Reason = reason
	m.maintenanceAdmissionLocked()
	return rec.status, nil
}

func (m *KitLeaseManager) runMaintenanceCleanupLocked(finishing bool) {
	drained := m.drained
	if m.refs == 0 {
		drained = make(chan struct{})
		close(drained)
	}
	m.finished = make(chan struct{})
	finished := m.finished
	generation := m.maintenance.status.Generation
	cleanupTimeout := m.cleanupTimeout
	go func() {
		defer close(finished)
		<-drained
		var err error
		if m.cleanup != nil {
			ctx, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
			err = m.cleanup(ctx)
			cancel()
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.maintenance == nil || m.maintenance.status.Generation != generation {
			return
		}
		if err != nil || m.closed {
			m.maintenance.status.State = "blocked"
			m.maintenance.status.Reason = "maintenance cleanup failed or agent shutting down; explicit finish required"
			m.maintenanceAdmissionLocked()
			return
		}
		if finishing {
			m.maintenance.status.State = "completed"
			m.maintenance.status.Reason = ""
			m.claim = kitlease.ClaimRequest{}
			m.token = ""
			m.status = kitlease.Status{
				State:           "free",
				Generation:      leaseSecret(),
				TargetReachable: true,
				TargetReady:     true,
			}
			return
		}
		m.maintenance.status.State = "ready"
		m.maintenance.status.Reason = ""
		m.maintenanceAdmissionLocked()
	}()
}

// Close stops timers, cancels active lease contexts, and waits briefly for cleanup to finish.
func (m *KitLeaseManager) Close() {
	if m == nil {
		return
	}
	m.mu.Lock()
	if !m.closed {
		m.closed = true
		if m.timer != nil {
			m.timer.Stop()
			m.timer = nil
		}
		if m.status.State == "held" {
			m.revokeLocked("agent shutdown")
		} else if m.cancel != nil {
			m.cancel()
			m.cancel = nil
		}
	}
	finished := m.finished
	m.mu.Unlock()
	if finished != nil {
		timer := time.NewTimer(5 * time.Second)
		defer timer.Stop()
		select {
		case <-finished:
		case <-timer.C:
		}
	}
}
