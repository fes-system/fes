package targetclient

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/fes-system/fes/sources/software/appliance"
	"github.com/fes-system/fes/sources/software/protocol"
)

type ApplianceStatus struct {
	Board             string   `json:"board,omitempty"`
	BootID            string   `json:"boot_id"`
	ImageSHA256       string   `json:"image_sha256"`
	Trial             bool     `json:"trial"`
	RawIdleReady      bool     `json:"raw_idle_ready"`
	Good              string   `json:"good"`
	Previous          string   `json:"previous"`
	Pending           string   `json:"pending"`
	TrialBootID       string   `json:"trial_boot_id"`
	TrialImage        string   `json:"trial_image"`
	Corrupt           bool     `json:"corrupt"`
	KeptImages        []string `json:"kept_images,omitempty"`
	KeptImagesCorrupt bool     `json:"kept_images_corrupt,omitempty"`
	FatIdleSHA256     string   `json:"fat_idle_sha256,omitempty"`
	IdleSHA256        string   `json:"idle_sha256,omitempty"`
	SplashWarning     string   `json:"splash_warning,omitempty"`
}

const (
	maxRollbackAttempts        = 3
	rollbackStatusObservations = 2
)

func (c *Client) ApplianceStatus(ctx context.Context) (ApplianceStatus, error) {
	var status ApplianceStatus
	err := c.doJSON(ctx, http.MethodGet, "/v1/update", nil, &status)
	return status, err
}

// ApplianceCapacity reads a point-in-time admission estimate without uploading.
// Stage remains authoritative; available space can change after this request.
func (c *Client) ApplianceCapacity(ctx context.Context, m appliance.Manifest) (appliance.Capacity, error) {
	return c.applianceCapacityForBoard(ctx, m, appliance.Board)
}

func isHTTPNotFound(err error) bool {
	var apiErr *protocol.APIError
	var statusErr *httpStatusError
	return errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound ||
		errors.As(err, &statusErr) && statusErr.status == http.StatusNotFound
}

func (c *Client) applianceCapacityForBoard(ctx context.Context, m appliance.Manifest, board string) (appliance.Capacity, error) {
	if err := m.ValidateForBoard(board); err != nil {
		return appliance.Capacity{}, err
	}
	q := url.Values{"image_sha256": {m.ImageSHA256}, "image_size": {fmt.Sprint(m.ImageSize)}}
	var capacity appliance.Capacity
	if err := c.doJSONQuery(ctx, http.MethodGet, "/v1/update/capacity", q, nil, &capacity); err != nil {
		if isHTTPNotFound(err) {
			return capacity, fmt.Errorf("kit software does not provide release capacity; update the kit software first: %w", err)
		}
		return capacity, fmt.Errorf("check release capacity: %w", err)
	}
	if capacity.Required < uint64(m.ImageSize) || (!capacity.Possible &&
		(capacity.Existing || capacity.Available >= capacity.Required || !capacity.SpillChecked)) {
		return appliance.Capacity{}, errors.New("invalid release capacity response")
	}
	return capacity, nil
}

// ApplianceImages lists published images in the kit release store.
func (c *Client) ApplianceImages(ctx context.Context) (appliance.StoredImages, error) {
	var images appliance.StoredImages
	if err := c.doJSON(ctx, http.MethodGet, "/v1/update/images", nil, &images); err != nil {
		if isHTTPNotFound(err) {
			return images, fmt.Errorf("kit software does not provide release image listing; update the kit software first: %w", err)
		}
		return images, err
	}
	if images.Images == nil {
		images.Images = []appliance.StoredImage{}
	}
	return images, nil
}

// InspectApplianceImages resolves the target endpoint and lists stored images.
func (c *Client) InspectApplianceImages(ctx context.Context, targetID string, resolve ResolveAppliance) (appliance.StoredImages, error) {
	if _, err := c.InspectAppliance(ctx, targetID, resolve); err != nil {
		return appliance.StoredImages{}, err
	}
	return c.ApplianceImages(ctx)
}

func (c *Client) mutateApplianceImage(ctx context.Context, targetID, path, actionName, image string, resolve ResolveAppliance) (ApplianceStatus, error) {
	if !appliance.ValidHash(image) {
		return ApplianceStatus{}, errors.New("image must be a 64-character lowercase SHA-256")
	}
	before, err := c.applianceBefore(ctx, targetID, resolve)
	if err != nil {
		return before, err
	}
	var updated ApplianceStatus
	if err = c.doJSON(ctx, http.MethodPost, path, map[string]string{"image_sha256": image}, &updated); err != nil {
		if isHTTPNotFound(err) {
			var apiErr *protocol.APIError
			if errors.As(err, &apiErr) && apiErr.Code == "UPDATE_NOT_FOUND" {
				return before, err
			}
			return before, fmt.Errorf("kit software does not provide release %s; update the kit software first: %w", actionName, err)
		}
		return before, err
	}
	return updated, nil
}

// KeepApplianceImage pins an existing image in the kit release store.
func (c *Client) KeepApplianceImage(ctx context.Context, targetID, image string, resolve ResolveAppliance) (ApplianceStatus, error) {
	return c.mutateApplianceImage(ctx, targetID, "/v1/update/keep", "keep", image, resolve)
}

// UnkeepApplianceImage removes an image pin from the kit release store.
func (c *Client) UnkeepApplianceImage(ctx context.Context, targetID, image string, resolve ResolveAppliance) (ApplianceStatus, error) {
	return c.mutateApplianceImage(ctx, targetID, "/v1/update/unkeep", "unkeep", image, resolve)
}

// DeleteApplianceImage deletes an unprotected image from the kit release store.
func (c *Client) DeleteApplianceImage(ctx context.Context, targetID, image string, resolve ResolveAppliance) (ApplianceStatus, error) {
	return c.mutateApplianceImage(ctx, targetID, "/v1/update/delete", "delete", image, resolve)
}
func (c *Client) StageAppliance(ctx context.Context, m appliance.Manifest, content io.Reader) error {
	return c.StageApplianceForBoard(ctx, m, content, appliance.Board)
}

// StageApplianceForBoard requires an independently selected board. The server
// checks that selection again against its image-pinned store.
func (c *Client) StageApplianceForBoard(ctx context.Context, m appliance.Manifest, content io.Reader, board string) error {
	if err := m.ValidateForBoard(board); err != nil {
		return err
	}
	if content == nil {
		return errors.New("missing release image")
	}
	c.reportProgress("upload start", fmt.Sprintf("%d bytes", m.ImageSize))
	upload := &applianceUploadProgress{reader: content, size: m.ImageSize, report: c.reportProgress, last: time.Now()}
	// The transport may still read the body after Do returns (an early reply).
	// Closing the wrapper first keeps every progress call on this goroutine's
	// side of the return, so hooks never race later phases or the caller.
	defer upload.finish()
	content = upload
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint("/v1/update/stage", nil).String(), readOnlyReader{Reader: content})
	if err != nil {
		return err
	}
	req.ContentLength = m.ImageSize
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("X-FogCast-Release-Manifest", base64.StdEncoding.EncodeToString(raw))
	if err = c.authorizeMutation(req); err != nil {
		return err
	}
	response, err := c.httpClient.Do(req)
	upload.finish()
	if err != nil {
		return err
	}
	defer response.Body.Close()
	var result ApplianceStatus
	if err := decodeResponse(response, &result); err != nil {
		return err
	}
	c.reportProgress("staged", m.ImageSHA256)
	return nil
}

type applianceUploadProgress struct {
	mu          sync.Mutex
	done        bool
	reader      io.Reader
	size, sent  int64
	last        time.Time
	lastPercent int64
	report      func(string, string)
}

// finish stops further reads and progress reports. It is idempotent.
func (p *applianceUploadProgress) finish() {
	p.mu.Lock()
	p.done = true
	p.mu.Unlock()
}

func (p *applianceUploadProgress) Read(b []byte) (int, error) {
	p.mu.Lock()
	done := p.done
	p.mu.Unlock()
	if done {
		return 0, io.ErrClosedPipe
	}
	// The source read is not under the lock, so a blocked read cannot stall finish.
	n, err := p.reader.Read(b)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.done {
		return n, err
	}
	p.sent += int64(n)
	percent := p.sent * 100 / p.size
	if p.sent == p.size || (p.sent > 0 && (time.Since(p.last) >= 10*time.Second || percent-p.lastPercent >= 10)) {
		p.report("upload", fmt.Sprintf("%d/%d bytes (%d%%)", p.sent, p.size, percent))
		p.last = time.Now()
		p.lastPercent = percent
	}
	return n, err
}
func (c *Client) ConfirmAppliance(ctx context.Context, bootID, image string) error {
	var ack struct {
		Confirmed bool `json:"confirmed"`
	}
	err := c.doJSON(ctx, http.MethodPost, "/v1/update/confirm", map[string]string{"boot_id": bootID, "image_sha256": image}, &ack)
	if err == nil && !ack.Confirmed {
		return errors.New("missing update confirmation acknowledgement")
	}
	return err
}

type ResolveAppliance func(context.Context, string) ([]string, error)

// InspectAppliance resolves a changed address using the recorded authenticated
// identity. It performs only reads and also works while a trial is unconfirmed.
func (c *Client) InspectAppliance(ctx context.Context, targetID string, resolve ResolveAppliance) (ApplianceStatus, error) {
	if targetID == "" {
		return ApplianceStatus{}, errors.New("missing target identity")
	}
	endpoint, status, err := c.findApplianceBoot(ctx, targetID, resolve)
	if err != nil {
		return status, err
	}
	if endpoint.String() != c.EndpointURL().String() {
		_, err = c.AdoptEndpoint(ctx, endpoint, false)
	}
	return status, err
}

// UpdateAppliance uploads once and activates once, then observes the changed
// authenticated boot before obtaining a new lease and confirming that trial.
// The caller supplies a bounded context and serializes use of this client.
func (c *Client) UpdateAppliance(ctx context.Context, targetID string, m appliance.Manifest, content io.Reader, resolve ResolveAppliance) (ApplianceStatus, error) {
	return c.UpdateApplianceForBoard(ctx, targetID, m, content, resolve, appliance.Board)
}

// UpdateApplianceForBoard also requires the authenticated target's reported
// board to match before reading or uploading the image. A legacy status with
// no board identifies only the existing DE10 protocol.
func (c *Client) UpdateApplianceForBoard(ctx context.Context, targetID string, m appliance.Manifest, content io.Reader, resolve ResolveAppliance, board string) (ApplianceStatus, error) {
	if err := m.ValidateForBoard(board); err != nil {
		return ApplianceStatus{}, err
	}
	before, err := c.applianceBefore(ctx, targetID, resolve)
	if err != nil {
		return before, err
	}
	reported := before.Board
	if reported == "" {
		reported = appliance.Board
	}
	if reported != board {
		return before, errors.New("target appliance board differs from selected release board")
	}
	c.reportProgress("check capacity", fmt.Sprintf("%d bytes", m.ImageSize))
	capacity, err := c.applianceCapacityForBoard(ctx, m, board)
	if err != nil {
		return before, err
	}
	if !capacity.Possible {
		detail := fmt.Sprintf("insufficient release storage: need %d bytes, available %d bytes, reclaimable image estimate %d bytes, spill available %t", capacity.Required, capacity.Available, capacity.Reclaimable, capacity.Spill)
		if capacity.UpperKnown {
			detail += fmt.Sprintf(", reclaimable upper bound %d bytes", capacity.ReclaimUpper)
		}
		return before, &protocol.APIError{Code: protocol.CodeUpdateNoSpace, StatusCode: http.StatusInsufficientStorage,
			Message: detail}
	}
	if err = c.StageApplianceForBoard(ctx, m, content, board); err != nil {
		return before, err
	}
	var accepted ApplianceStatus
	err = c.doJSON(ctx, http.MethodPost, "/v1/update/activate", map[string]string{"image_sha256": m.ImageSHA256}, &accepted)
	if err == nil {
		c.reportProgress("activation accepted", m.ImageSHA256)
	} else {
		c.reportProgress("activation response lost", err.Error())
	}
	return c.finishAppliance(ctx, targetID, before, m.ImageSHA256, err, resolve)
}

func (c *Client) RollbackAppliance(ctx context.Context, targetID string, resolve ResolveAppliance) (ApplianceStatus, error) {
	before, err := c.applianceBefore(ctx, targetID, resolve)
	if err != nil {
		return before, err
	}
	if !appliance.ValidHash(before.Previous) {
		return before, errors.New("no previous release to roll back to")
	}
	var lastErr error
	for attempt := 1; attempt <= maxRollbackAttempts; attempt++ {
		var accepted ApplianceStatus
		lastErr = c.doJSON(ctx, http.MethodPost, "/v1/update/rollback", nil, &accepted)
		if lastErr == nil {
			c.reportProgress("activation accepted", before.Previous)
			return c.finishAppliance(ctx, targetID, before, before.Previous, nil, resolve)
		}
		if definiteActivationRejection(lastErr) {
			c.reportProgress("activation rejected", lastErr.Error())
			return before, lastErr
		}
		if isUnavailableAPIError(lastErr) {
			c.reportProgress("activation outcome uncertain", lastErr.Error())
		} else {
			c.reportProgress("activation response lost", lastErr.Error())
		}
		retry, current, observeErr := c.rollbackStatusAllowsRetry(ctx, targetID, before, before.Previous, resolve)
		if observeErr != nil {
			return c.finishAppliance(ctx, targetID, before, before.Previous, errors.Join(lastErr, observeErr), resolve)
		}
		if !retry {
			// Status changed in a way that may prove rollback was accepted. The
			// original 503 can contain an APIError, but it is still ambiguous here.
			return c.finishAppliance(ctx, targetID, before, before.Previous, nil, resolve)
		}
		if attempt == maxRollbackAttempts {
			return current, fmt.Errorf("rollback remained unaccepted after %d attempts: %w", maxRollbackAttempts, lastErr)
		}
		c.reportProgress("rollback retry", fmt.Sprintf("status still shows boot=%s image=%s with no pending image (%d/%d)", current.BootID, current.ImageSHA256, attempt+1, maxRollbackAttempts))
	}
	return before, fmt.Errorf("rollback did not start: %w", lastErr)
}

// rollbackStatusAllowsRetry retries the side-effecting rollback only after two
// consecutive authenticated reads prove that the same stable boot still runs
// and no image is pending. If activation may have committed, the caller polls
// for its boot instead of sending another mutation.
func (c *Client) rollbackStatusAllowsRetry(ctx context.Context, targetID string, before ApplianceStatus, expected string, resolve ResolveAppliance) (bool, ApplianceStatus, error) {
	var last ApplianceStatus
	for observation := 0; observation < rollbackStatusObservations; observation++ {
		endpoint, status, err := c.findApplianceBoot(ctx, targetID, resolve)
		if err != nil {
			return false, status, fmt.Errorf("inspect rollback outcome: %w", err)
		}
		if endpoint.String() != c.EndpointURL().String() {
			if _, err := c.AdoptEndpoint(ctx, endpoint, false); err != nil {
				return false, status, fmt.Errorf("adopt rollback status endpoint: %w", err)
			}
		}
		last = status
		if status.Corrupt {
			return false, status, errors.New("rollback outcome has corrupt target state")
		}
		if status.BootID != before.BootID || status.ImageSHA256 != before.ImageSHA256 || status.Pending == expected || status.TrialImage == expected {
			return false, status, nil
		}
		if status.Trial || status.Pending != "" || status.Good != before.Good || status.Previous != before.Previous {
			return false, status, fmt.Errorf("rollback outcome changed unexpectedly: boot=%s image=%s good=%s previous=%s pending=%s trial=%t", status.BootID, status.ImageSHA256, status.Good, status.Previous, status.Pending, status.Trial)
		}
		if observation+1 < rollbackStatusObservations && !waitAppliancePoll(ctx) {
			return false, status, ctx.Err()
		}
	}
	return true, last, nil
}

func (c *Client) applianceBefore(ctx context.Context, targetID string, resolve ResolveAppliance) (ApplianceStatus, error) {
	status, err := c.InspectAppliance(ctx, targetID, resolve)
	if err != nil {
		return status, err
	}
	c.reportProgress("inspect/before", fmt.Sprintf("boot=%s image=%s good=%s", status.BootID, status.ImageSHA256, status.Good))
	if status.Trial || status.Corrupt || status.Pending != "" {
		return status, errors.New("target release is not in a stable update state")
	}
	return status, nil
}

func (c *Client) finishAppliance(ctx context.Context, targetID string, before ApplianceStatus, expected string, activationErr error, resolve ResolveAppliance) (ApplianceStatus, error) {
	// BUSY is a typed admission rejection; other structured 503 responses may
	// follow an accepted rollback, so reconcile their outcome with read-only
	// boot observations instead of treating the status code as proof of refusal.
	if definiteActivationRejection(activationErr) {
		return before, activationErr
	}
	// The activation may have committed even if its response was lost. Stop the
	// pre-reboot renewal loop immediately; observation below makes no mutations.
	c.InvalidateKitSession()
	return c.waitApplianceConfirmation(ctx, targetID, expected, before.BootID, false, activationErr, resolve)
}

func isUnavailableAPIError(err error) bool {
	var apiErr *protocol.APIError
	return errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusServiceUnavailable
}

func definiteActivationRejection(err error) bool {
	var apiErr *protocol.APIError
	if !errors.As(err, &apiErr) {
		return false
	}
	return apiErr.StatusCode != http.StatusServiceUnavailable || apiErr.Code == protocol.CodeBusy
}

// ConfirmApplianceTrial resumes confirmation of an expected release without staging or activation.
func (c *Client) ConfirmApplianceTrial(ctx context.Context, targetID, expected string, resolve ResolveAppliance) (ApplianceStatus, error) {
	if !appliance.ValidHash(expected) {
		return ApplianceStatus{}, errors.New("expected image must be a 64-character lowercase SHA-256")
	}
	return c.waitApplianceConfirmation(ctx, targetID, expected, "", true, nil, resolve)
}

func (c *Client) waitApplianceConfirmation(ctx context.Context, targetID, expected, beforeBoot string, resume bool, initialErr error, resolve ResolveAppliance) (ApplianceStatus, error) {
	var (
		lastErr                 = initialErr
		candidateBootID         string
		confirmationEndpoint    string
		confirmationBootID      string
		confirmationReady       bool
		confirmationAttempted   bool
		nextConfirmationAttempt time.Time
		lastStatus              ApplianceStatus
		lastPhase               string
		lastWait                time.Time
		seenBoot                string
		started                 = time.Now()
	)
	event := func(phase, detail string) {
		c.reportProgress(phase, detail)
		lastPhase = phase
		lastWait = time.Now()
	}
	progress := func(phase, detail string) {
		if phase != lastPhase {
			event(phase, detail)
		} else if time.Since(lastWait) >= 30*time.Second {
			event(phase, fmt.Sprintf("still waiting after %s; %s", time.Since(started).Round(time.Second), detail))
		}
	}
	expired := func() (ApplianceStatus, error) {
		return lastStatus, fmt.Errorf("update outcome unconfirmed (last phase: %s); run fes-update --action confirm: %w", lastPhase, errors.Join(ctx.Err(), lastErr))
	}
	for {
		if err := ctx.Err(); err != nil {
			return expired()
		}
		endpoint, status, err := c.findApplianceBoot(ctx, targetID, resolve)
		if err != nil {
			lastErr = err
			progress("old boot gone", "target unreachable")
			if !waitAppliancePoll(ctx) {
				return expired()
			}
			continue
		}
		lastStatus = status
		if !resume && status.BootID == beforeBoot {
			progress("waiting for new boot", "activation may still be pending")
			if !waitAppliancePoll(ctx) {
				return expired()
			}
			continue
		}
		if resume && status.BootID != candidateBootID {
			candidateBootID = status.BootID
			confirmationReady = false
		}
		if seenBoot != status.BootID {
			event("new boot seen", fmt.Sprintf("boot=%s image=%s trial=%t", status.BootID, status.ImageSHA256, status.Trial))
			seenBoot = status.BootID
		}
		if status.Corrupt {
			return status, errors.New("target boot selection state is corrupt")
		}
		if status.ImageSHA256 == expected && !status.Trial && status.Good == expected && status.Pending == "" && (resume || status.RawIdleReady) {
			event("confirmed", fmt.Sprintf("boot=%s image=%s", status.BootID, expected))
			return status, nil
		}
		if resume && !status.Trial && status.Pending == expected && status.ImageSHA256 != expected && status.Good == status.ImageSHA256 {
			progress("waiting for new boot", "expected image pending activation")
			if !waitAppliancePoll(ctx) {
				return expired()
			}
			continue
		}
		if status.ImageSHA256 != expected {
			return status, fmt.Errorf("target booted unexpected image %s; expected %s; candidate was not confirmed", status.ImageSHA256, expected)
		}
		if !resume && candidateBootID == "" {
			candidateBootID = status.BootID
		} else if !resume && status.BootID != candidateBootID {
			return status, errors.New("target boot identity changed before confirmation")
		}
		if !status.Trial {
			return status, errors.New("expected image is running without a confirmable trial or durable good state")
		}
		if !status.RawIdleReady {
			progress("waiting for raw_idle_ready", fmt.Sprintf("boot=%s", status.BootID))
		} else {
			if !confirmationReady || confirmationEndpoint != endpoint.String() || confirmationBootID != status.BootID {
				ownership, adoptErr := c.AdoptEndpoint(ctx, endpoint, true)
				if adoptErr != nil {
					lastErr = adoptErr
					progress("waiting for lease", adoptErr.Error())
				} else if ownership.State != "free" {
					lastErr = fmt.Errorf("target ownership is %s", ownership.State)
					progress("waiting for lease", lastErr.Error())
				} else {
					confirmationEndpoint = endpoint.String()
					confirmationBootID = status.BootID
					confirmationReady = true
					confirmationAttempted = false
					nextConfirmationAttempt = time.Time{}
				}
			}
			if confirmationReady && confirmationEndpoint == endpoint.String() && confirmationBootID == status.BootID && (!confirmationAttempted || !time.Now().Before(nextConfirmationAttempt)) {
				confirmErr := c.ConfirmAppliance(ctx, status.BootID, expected)
				if c.kitLease != nil && c.kitLease.Held() && !confirmationAttempted {
					event("lease claimed", fmt.Sprintf("boot=%s", status.BootID))
				}
				event("confirm sent", fmt.Sprintf("boot=%s image=%s", status.BootID, expected))
				confirmationAttempted = true
				nextConfirmationAttempt = time.Now().Add(time.Second)
				if confirmErr != nil {
					lastErr = confirmErr
					event("confirm result", confirmErr.Error())
				} else {
					event("confirm result", "acknowledged; verifying durable state")
				}
			}
		}
		if !waitAppliancePoll(ctx) {
			return expired()
		}
	}
}

func waitAppliancePoll(ctx context.Context) bool {
	timer := time.NewTimer(500 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (c *Client) findApplianceBoot(ctx context.Context, targetID string, resolve ResolveAppliance) (*url.URL, ApplianceStatus, error) {
	probe := func(base *url.URL) (ApplianceStatus, error) {
		short, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		peer := c.Peer(base)
		health, err := peer.Health(short)
		if err != nil {
			return ApplianceStatus{}, err
		}
		if health.TargetID != targetID || health.BootID == "" {
			return ApplianceStatus{}, errors.New("discovered target identity mismatch")
		}
		status, err := peer.ApplianceStatus(short)
		if err != nil {
			return status, err
		}
		if status.BootID != health.BootID || !appliance.ValidHash(status.ImageSHA256) {
			return status, errors.New("inconsistent boot identity")
		}
		return status, nil
	}
	base := c.EndpointURL()
	if status, err := probe(base); err == nil {
		return base, status, nil
	}
	if resolve == nil {
		return nil, ApplianceStatus{}, errors.New("target unavailable")
	}
	lookup, cancel := context.WithTimeout(ctx, 2*time.Second)
	addresses, err := resolve(lookup, targetID)
	cancel()
	if err != nil {
		return nil, ApplianceStatus{}, err
	}
	var matched *url.URL
	var result ApplianceStatus
	seen := map[string]bool{}
	for _, address := range addresses {
		u, err := url.Parse(address)
		if err != nil || u.Scheme != "http" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") || seen[u.String()] {
			continue
		}
		seen[u.String()] = true
		status, err := probe(u)
		if err != nil {
			continue
		}
		if matched != nil {
			return nil, ApplianceStatus{}, errors.New("multiple endpoints claim the same target identity")
		}
		matched, result = u, status
	}
	if matched == nil {
		return nil, result, errors.New("target unavailable after discovery")
	}
	return matched, result, nil
}
