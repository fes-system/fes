package targetclient

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/fes-system/fes/sources/software/kitlease"
	"github.com/fes-system/fes/sources/software/protocol"
)

const KitLeaseHeader = "X-FogCast-Kit-Lease"

const (
	kitRenewInterval = 20 * time.Second
	kitRenewTimeout  = 5 * time.Second
	kitRenewRetry    = 3 * time.Second
)

// ErrKitLeaseLost supports errors.Is at the client boundary. Its public ownership
// code survives service normalization; lease loss is not a transport failure.
var ErrKitLeaseLost = &protocol.APIError{
	Code:    protocol.CodeKitLeaseDenied,
	Message: "kit lease unavailable; inspect target ownership before starting a new session",
	Phase:   "recovery",
}

type kitLeaseStatus = kitlease.Status
type kitLeaseGrant = kitlease.Grant

// leaseMutex permits a read waiting to resume the local grant to honor its
// request deadline, while keeping lease mutations serialized as before.
// Its zero value is ready to use.
type leaseMutex struct {
	once sync.Once
	sem  chan struct{}
}

func (m *leaseMutex) init() {
	m.once.Do(func() {
		m.sem = make(chan struct{}, 1)
		m.sem <- struct{}{}
	})
}

func (m *leaseMutex) Lock() {
	m.init()
	<-m.sem
}

func (m *leaseMutex) LockContext(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.init()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-m.sem:
		if err := ctx.Err(); err != nil {
			m.Unlock()
			return err
		}
		return nil
	}
}

func (m *leaseMutex) Unlock() { m.sem <- struct{}{} }

// KitLease is owned by one application and shared explicitly with its target
// and input clients. It never takes over another owner or retries mutations.
type KitLease struct {
	mu                        leaseMutex
	client                    *Client
	owner, purpose, requestID string
	grant                     kitLeaseGrant
	localExpiry               time.Time
	lost, closed              bool
	localHost                 bool
	cancel                    context.CancelFunc
	// resumeSettled records that the agent answered a local resume with
	// 403 KIT_LEASE_REQUIRED: it holds no local grant this host can
	// recover. Observation then stops probing resume until the lease
	// generation changes to a new local-owner grant or this client drops a
	// grant it held. settledGeneration is the generation observed for that
	// answer; settledObserved is false until an ownership read records it.
	resumeSettled     bool
	settledObserved   bool
	settledGeneration string
}

// localKitOwner is the owner name of the agent-held kit-local grant.
const localKitOwner = "fogcast@kit"

func NewKitLease(base *url.URL, bearer string, client *http.Client, owner, purpose string) *KitLease {
	return &KitLease{client: NewClient(base, bearer, client), owner: owner, purpose: purpose}
}

// NewLocalKitLease uses the agent-owned kit-local grant, recoverable after a host restart.
func NewLocalKitLease(base *url.URL, bearer string, client *http.Client) *KitLease {
	l := NewKitLease(base, bearer, client, localKitOwner, "local host session")
	l.localHost = true
	return l
}

// resumeLocal recovers an existing local grant without claiming a free kit.
// Resume exists for a grant the agent still holds after a host restart; the
// agent revokes every grant when it starts. Status and AdoptEndpoint call this
// before each observation, so an agent answering 403 KIT_LEASE_REQUIRED
// latches "nothing to resume" until the lease generation changes (see
// noteLocalOwnershipLocked) instead of being asked several times a second.
func (l *KitLease) resumeLocal(ctx context.Context) error {
	if l == nil || !l.localHost {
		return nil
	}
	if err := l.mu.LockContext(ctx); err != nil {
		return err
	}
	defer l.mu.Unlock()
	if l.closed || l.lost || l.grant.Token != "" || l.resumeSettled {
		return nil
	}
	var grant kitLeaseGrant
	start := time.Now()
	code, err := l.requestStatus(ctx, "/v1/kit/local/resume", "", &grant)
	if err != nil {
		if code == http.StatusForbidden {
			// Only the lease manager's typed refusal proves there is no
			// local grant. Any other 403, such as the loopback check's
			// plain-text refusal, is not latched; status observation
			// continues either way.
			if kitLeaseRequired(err) {
				l.resumeSettled = true
				l.settledObserved = false
				l.settledGeneration = ""
			}
			return nil
		}
		var apiErr *protocol.APIError
		if code == http.StatusServiceUnavailable && errors.As(err, &apiErr) && apiErr.Code == protocol.CodeBusy {
			// The software activation fence rejects lease resumes while the
			// supervisor owns maintenance. This request did not reach the lease
			// manager; continue with read-only ownership and status observation.
			return nil
		}
		return err
	}
	if !validKitGrant(grant, start) {
		return ErrKitLeaseLost
	}
	l.installGrantLocked(grant, start)
	return nil
}

func (l *KitLease) installGrantLocked(grant kitLeaseGrant, start time.Time) {
	l.grant = grant
	l.localExpiry = start.Add(time.Duration(grant.Status.ExpiresInMS) * time.Millisecond)
	ctx, cancel := context.WithCancel(context.Background())
	l.cancel = cancel
	go l.renewLoop(ctx)
}

func (l *KitLease) Authorize(r *http.Request, acquire bool) error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed || l.lost {
		return ErrKitLeaseLost
	}
	if l.grant.Token == "" {
		if !acquire {
			return ErrKitLeaseLost
		}
		if err := l.claimLocked(r.Context()); err != nil {
			return err
		}
	}
	if !time.Now().Before(l.localExpiry) {
		l.invalidateLocked()
		return ErrKitLeaseLost
	}
	r.Header.Set(KitLeaseHeader, l.grant.Token)
	return nil
}

// Acquire reconciles current ownership before a caller performs a leased
// recovery operation. It claims only a free remote kit and never takes over a
// grant held by another session.
func (l *KitLease) Acquire(ctx context.Context) error {
	if l == nil || l.client == nil {
		return ErrKitLeaseLost
	}
	if l.localHost {
		if err := l.resumeLocal(ctx); err != nil {
			return err
		}
		request, err := http.NewRequestWithContext(ctx, http.MethodPost, l.client.endpoint("/v1/stop", nil).String(), nil)
		if err != nil {
			return err
		}
		return l.Authorize(request, true)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return ErrKitLeaseLost
	}
	var ownership KitOwnership
	if err := l.client.doJSON(ctx, http.MethodGet, "/v1/kit/lease", nil, &ownership); err != nil {
		return err
	}
	switch ownership.State {
	case "free":
		// A reboot can clear the target's lease while this client still has an
		// unexpired token. Drop that local authority only after the target
		// confirms it is free, then make a new explicit claim.
		l.invalidateLocked()
		l.lost = false
		l.requestID = ""
		l.localExpiry = time.Time{}
		return l.claimLocked(ctx)
	case "held":
		if ownership.Generation == "" {
			return ErrKitLeaseLost
		}
		if l.grant.Token != "" && l.grant.Status.Generation == ownership.Generation {
			if !l.lost && time.Now().Before(l.localExpiry) {
				return nil
			}
			return l.renewForAcquireLocked(ctx, ownership.Generation)
		}
		return &protocol.APIError{Code: protocol.CodeKitLeaseBusy, Message: "another session owns the kit", Phase: "recovery"}
	case "blocked", "revoking", "maintenance", "recovery-required":
		return &protocol.APIError{Code: protocol.CodeKitLeaseDenied, Message: "kit is not available for recovery", Phase: "recovery"}
	default:
		return errors.New("invalid kit ownership state")
	}
}

func (l *KitLease) claimLocked(ctx context.Context) error {
	if l.requestID == "" {
		var b [32]byte
		if _, err := rand.Read(b[:]); err != nil {
			return err
		}
		l.requestID = hex.EncodeToString(b[:])
	}
	var grant kitLeaseGrant
	requestStart := time.Now()
	var err error
	if l.localHost {
		err = l.request(ctx, "/v1/kit/local/claim", "", &grant)
	} else {
		err = l.client.doJSON(ctx, http.MethodPost, "/v1/kit/claim", map[string]string{"request_id": l.requestID, "owner": l.owner, "purpose": l.purpose}, &grant)
	}
	if err != nil {
		return err
	}
	if !validKitGrant(grant, requestStart) {
		l.lost = true
		return ErrKitLeaseLost
	}
	l.installGrantLocked(grant, requestStart)
	return nil
}

func (l *KitLease) renewForAcquireLocked(ctx context.Context, generation string) error {
	var next kitLeaseGrant
	requestStart := time.Now()
	_, err := l.requestStatus(ctx, "/v1/kit/renew", l.grant.Token, &next)
	if err != nil {
		return err
	}
	if !validKitGrant(next, requestStart) || next.Token != l.grant.Token || next.Status.Generation != generation {
		l.invalidateLocked()
		return ErrKitLeaseLost
	}
	if l.cancel != nil {
		l.cancel()
	}
	l.grant = next
	l.localExpiry = requestStart.Add(time.Duration(next.Status.ExpiresInMS) * time.Millisecond)
	l.lost = false
	leaseCtx, cancel := context.WithCancel(context.Background())
	l.cancel = cancel
	go l.renewLoop(leaseCtx)
	return nil
}

func validKitGrant(g kitLeaseGrant, requestStart time.Time) bool {
	// The kit may boot without an RTC. Only local monotonic time governs client
	// expiry; target wall time is display-only. Charge all round-trip time.
	return g.Token != "" && g.Status.State == "held" && g.Status.Generation != "" &&
		g.Status.ExpiresInMS > 0 && g.Status.ExpiresInMS <= int64((24*time.Hour)/time.Millisecond) &&
		time.Now().Before(requestStart.Add(time.Duration(g.Status.ExpiresInMS)*time.Millisecond))
}

// noteLocalOwnershipLocked records the ownership observed while resume is
// latched. The first read after the refusal records its generation. A later
// read re-arms resume only for a grant held by the local owner under a
// different generation. Caller holds l.mu.
func (l *KitLease) noteLocalOwnershipLocked(ownership KitOwnership) {
	if !l.localHost || !l.resumeSettled {
		return
	}
	if !l.settledObserved {
		l.settledObserved = true
		l.settledGeneration = ownership.Generation
		return
	}
	if ownership.State == "held" && ownership.Owner == localKitOwner && ownership.Generation != l.settledGeneration {
		l.resumeSettled = false
	}
}

// kitLeaseRequired reports the lease manager's typed KIT_LEASE_REQUIRED refusal.
func kitLeaseRequired(err error) bool {
	var api *protocol.APIError
	return errors.As(err, &api) && api != nil && string(api.Code) == "KIT_LEASE_REQUIRED"
}

func (l *KitLease) invalidateLocked() {
	if l.grant.Token != "" {
		// Dropping a held grant re-arms resume: the agent may still hold it.
		l.resumeSettled = false
	}
	l.lost = true
	l.grant = kitLeaseGrant{}
	if l.cancel != nil {
		l.cancel()
		l.cancel = nil
	}
}

// renewLoop renews every kitRenewInterval. After an attempt the kit left
// unanswered it asks again after kitRenewRetry, for as long as the last
// confirmed grant runs: a kit writing a large game to its card can stay
// silent for tens of seconds and still hold the lease.
func (l *KitLease) renewLoop(ctx context.Context) {
	timer := time.NewTimer(kitRenewInterval)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			if l.renew(ctx) {
				timer.Reset(kitRenewRetry)
			} else {
				timer.Reset(kitRenewInterval)
			}
		}
	}
}

// renew makes one renewal attempt. retry reports that the kit neither renewed
// nor refused the grant, which stays valid until its unchanged local expiry.
func (l *KitLease) renew(parent context.Context) (retry bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	// Release cancels the old loop while holding this mutex. A timer already
	// selected by that loop may only acquire the mutex after a new claim;
	// cancellation must be checked before inspecting or invalidating its grant.
	if parent.Err() != nil || l.closed || l.lost || l.grant.Token == "" {
		return false
	}
	requestStart := time.Now()
	if !requestStart.Before(l.localExpiry) {
		l.invalidateLocked()
		return false
	}
	ctx, cancel := context.WithTimeout(parent, kitRenewTimeout)
	defer cancel()
	var next kitLeaseGrant
	status, err := l.requestStatus(ctx, "/v1/kit/renew", l.grant.Token, &next)
	if err != nil {
		// The kit keeps this exact grant until it expires or is revoked, and
		// renewing it twice is harmless. Without an answer, or after a
		// retryable server error, the grant therefore stands while local time
		// proves it valid. Denial and malformed replies fail closed.
		transient := status == 0 || status == http.StatusOK && errors.Is(err, context.DeadlineExceeded) || status == http.StatusRequestTimeout || status == http.StatusTooManyRequests || status >= 500 && status <= 599
		if !transient || !time.Now().Before(l.localExpiry) {
			l.invalidateLocked()
			return false
		}
		return true
	}
	if !validKitGrant(next, requestStart) || next.Token != l.grant.Token || next.Status.Generation != l.grant.Status.Generation {
		l.invalidateLocked()
		return false
	}
	l.grant = next
	l.localExpiry = requestStart.Add(time.Duration(next.Status.ExpiresInMS) * time.Millisecond)
	return false
}
func (l *KitLease) request(ctx context.Context, path, token string, result any) error {
	_, err := l.requestStatus(ctx, path, token, result)
	return err
}

// requestStatus posts a kit-lease mutation and returns the HTTP status.
// The status is zero when the request is not sent.
func (l *KitLease) requestStatus(ctx context.Context, path, token string, result any) (int, error) {
	req, err := http.NewRequestWithContext(ctx, "POST", l.client.endpoint(path, nil).String(), nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+l.client.token)
	req.Header.Set(KitLeaseHeader, token)
	resp, err := l.client.httpClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	return resp.StatusCode, decodeResponse(resp, result)
}

// Release relinquishes this application's grant only. A failed renewal never
// reacquires ownership for cleanup. The target performs serialized cleanup.
// A failed release keeps the local grant so the owner can retry; dropping the
// token while the target still holds it would hide the mutator from this client.
func (l *KitLease) Release(ctx context.Context) error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	_, err := l.releaseLocked(ctx, false)
	return err
}

// ReleaseGrant relinquishes this application's grant the way Release does.
// A kit that answers the grant is not held — HTTP 404, HTTP 409, or
// KIT_LEASE_REQUIRED (missing, expired, or superseded) — forgets the local
// grant: the token and request id are cleared, renewal is not restarted,
// and lost is not set, so a later claim on this kit still works. notHeld is
// then true. Any other failure keeps the grant and restarts renewal when
// the lease is still open. No token held returns (false, nil) and sends
// no request.
func (l *KitLease) ReleaseGrant(ctx context.Context) (notHeld bool, err error) {
	if l == nil {
		return false, nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.releaseLocked(ctx, true)
}

// releaseLocked posts /v1/kit/release. Caller holds l.mu. forgetNotHeld
// drops a grant the kit reports it does not have, without setting lost and
// without restarting renewal. Release passes false, so that answer stays a
// retryable failure and the local grant is kept.
func (l *KitLease) releaseLocked(ctx context.Context, forgetNotHeld bool) (bool, error) {
	if l.cancel != nil {
		l.cancel()
		l.cancel = nil
	}
	token := l.grant.Token
	if token == "" {
		l.requestID = ""
		return false, nil
	}
	var status kitLeaseStatus
	code, err := l.requestStatus(ctx, "/v1/kit/release", token, &status)
	if err != nil {
		if forgetNotHeld && kitGrantNotHeld(code, err) {
			l.grant = kitLeaseGrant{}
			l.requestID = ""
			return true, nil
		}
		if !l.closed && !l.lost && l.cancel == nil {
			renewCtx, cancel := context.WithCancel(context.Background())
			l.cancel = cancel
			go l.renewLoop(renewCtx)
		}
		return false, err
	}
	l.grant = kitLeaseGrant{}
	l.requestID = ""
	return false, nil
}

// kitGrantNotHeld reports a release the kit rejected because this grant is
// already gone: unknown (404), conflict (409), or missing, expired, or
// superseded (403 KIT_LEASE_REQUIRED).
func kitGrantNotHeld(status int, err error) bool {
	if status == http.StatusNotFound || status == http.StatusConflict {
		return true
	}
	return kitLeaseRequired(err)
}
func (l *KitLease) Close(ctx context.Context) error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	l.closed = true
	if l.localHost {
		if l.cancel != nil {
			l.cancel()
			l.cancel = nil
		}
		l.mu.Unlock()
		return nil
	}
	l.mu.Unlock()
	return l.Release(ctx)
}
func (c *Client) WithKitLease(l *KitLease) *Client { c.kitLease = l; return c }
func (c *Client) KitLease() *KitLease              { return c.kitLease }

func (c *Client) KitLeaseStatus(ctx context.Context) (kitlease.Status, error) {
	var status kitlease.Status
	err := c.doJSON(ctx, http.MethodGet, "/v1/kit/lease", nil, &status)
	return status, err
}

func (l *KitLease) Held() bool { return l.CurrentToken() != "" }

// Ownership reports the grant this session currently holds.
// generation is empty when the session does not hold a current grant.
func (l *KitLease) Ownership() (owned bool, generation string) {
	if l == nil {
		return false, ""
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed || l.lost || l.grant.Token == "" || l.grant.Status.Generation == "" {
		return false, ""
	}
	if !time.Now().Before(l.localExpiry) {
		return false, ""
	}
	return true, l.grant.Status.Generation
}

// MeshKitLease is the session-owned kit grant Ensure consults.
// A client with no current grant is not an owned binding.
func (c *Client) MeshKitLease() (bool, string) {
	if c == nil {
		return false, ""
	}
	return c.kitLease.Ownership()
}

// MeshKitLeaseAbandoned reports a grant this session held and then
// lost, closed, or let expire. A client that never claimed is not
// abandoned.
func (c *Client) MeshKitLeaseAbandoned() bool {
	if c == nil || c.kitLease == nil {
		return false
	}
	return c.kitLease.Abandoned()
}

// Abandoned reports a grant that is no longer usable. A lease that
// never claimed is not abandoned.
func (l *KitLease) Abandoned() bool {
	if l == nil {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed || l.lost {
		return true
	}
	if l.grant.Token != "" && !time.Now().Before(l.localExpiry) {
		return true
	}
	return false
}
func (c *Client) authorizeMutation(r *http.Request) error {
	gated, acquire := kitMutation(r.URL.Path)
	if !gated {
		return nil
	}
	if r.Method == http.MethodPost && r.URL.Path == "/v1/update/rollback" && c.kitLease != nil && !c.kitLease.Held() {
		// A completed-but-blocked software maintenance reservation prevents a
		// new execution lease. Probe its durable state before claiming: only that
		// exact state may use the updater's independent stop/idle/reboot path.
		var maintenance kitlease.MaintenanceStatus
		if err := c.doJSON(r.Context(), http.MethodGet, "/v1/kit/maintenance", nil, &maintenance); err != nil {
			return &protocol.APIError{Code: protocol.CodeBusy, Message: "could not verify kit maintenance before appliance rollback; no rollback request was sent", Cause: err}
		}
		switch maintenance.State {
		case "blocked":
			return nil
		case "", "none", "completed":
			// Ordinary rollback still acquires the execution lease below.
		default:
			return &protocol.APIError{Code: protocol.CodeBusy, Message: "appliance rollback is blocked by active kit maintenance", Phase: "admission"}
		}
	}
	return c.kitLease.Authorize(r, acquire)
}

// kitMutation reports whether path is a kit-lease mutation and whether
// it may claim. Mesh content paths match a base URL prefix as well as
// the exact route, so a remote rooted under a prefix still carries the
// lease header.
func kitMutation(path string) (gated, acquire bool) {
	switch path {
	case "/v1/library/core/load", "/v1/library/core/compose", "/v1/library/core/settings", "/v1/library/core/options", "/v1/library/media/record/discard", "/v1/library/disk-images", "/v1/library/disc-images", "/v1/library/soundfonts", "/v1/launch", "/v2/launch", "/v1/development/rbf", "/v1/development/core", "/v1/kit/reboot", "/v1/kit/shutdown", "/v1/update/stage", "/v1/update/rollback", "/v1/update/confirm", "/v1/update/keep", "/v1/update/unkeep", "/v1/update/delete", "/v1/mesh/content/pull":
		return true, true
	case "/v1/session/recording", "/v1/stop", "/v1/zx81-tape/capture", "/v1/zx81-tape/acknowledge", "/v1/development/reboot", "/v1/update/activate", "/v1/mesh/content/link":
		return true, false
	}
	if strings.HasSuffix(path, "/v1/mesh/content/pull") {
		return true, true
	}
	if strings.HasSuffix(path, "/v1/mesh/content/link") {
		return true, false
	}
	return false, false
}

// AuthorizeMutation applies the host kit-lease rule for r.
// Content pull acquires the session grant. Content link requires it.
func (c *Client) AuthorizeMutation(r *http.Request) error {
	if c == nil {
		return ErrKitLeaseLost
	}
	return c.authorizeMutation(r)
}

// AcquireContentPullLease claims this session's kit grant the way a
// content pull does. A kit held by another session returns that claim
// error and does not steal. The call does not copy bytes.
func (c *Client) AcquireContentPullLease(ctx context.Context) error {
	if c == nil {
		return ErrKitLeaseLost
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint("/v1/mesh/content/pull", nil).String(), nil)
	if err != nil {
		return err
	}
	return c.authorizeMutation(request)
}

// ReleaseContentPullLease drops the grant this client holds. A fresh
// mesh ensure that fails after claiming uses it. A grant the session
// already held is not released by that path.
func (c *Client) ReleaseContentPullLease(ctx context.Context) error {
	if c == nil || c.kitLease == nil {
		return ErrKitLeaseLost
	}
	return c.kitLease.Release(ctx)
}

// ReleaseKitGrant releases the session grant on this client.
// A nil client or a client without a lease returns ErrKitLeaseLost.
// notHeld is true when the kit reports that this grant is already gone.
func (c *Client) ReleaseKitGrant(ctx context.Context) (notHeld bool, err error) {
	if c == nil || c.kitLease == nil {
		return false, ErrKitLeaseLost
	}
	return c.kitLease.ReleaseGrant(ctx)
}

// ownsCurrentGrant confirms dispatch authority at reply processing without
// renewing or claiming. A stale token may remain before the renewal loop runs.
func (l *KitLease) ownsCurrentGrant(token string) bool {
	if l == nil {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return token != "" && !l.closed && !l.lost && l.grant.Token == token && time.Now().Before(l.localExpiry)
}

func (l *KitLease) CurrentToken() string {
	if l == nil {
		return ""
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.grant.Token
}
func (l *KitLease) AuthorizeExisting(r *http.Request, token string) error {
	if l == nil {
		return nil
	}
	if err := l.Authorize(r, false); err != nil {
		return err
	}
	if token == "" || r.Header.Get(KitLeaseHeader) != token {
		return ErrKitLeaseLost
	}
	return nil
}
