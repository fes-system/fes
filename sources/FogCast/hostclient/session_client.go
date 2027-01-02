package hostclient

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/protocol"
)

// Session loads GET /api/v1/session using the normal polling client.
func (c *Client) Session(ctx context.Context) (SessionResult, error) {
	order := c.beginSessionObservation()
	result, err := GetSession(ctx, c.httpClient, c.baseURL, maxResponseBytes)
	if err == nil {
		c.recordSessionObservation(order, result)
	}
	return result, err
}

// coreEntryIDPrefix starts the game ID of every core entry (catalog.CorePlatform).
const coreEntryIDPrefix = "fpga-"

// Launch posts {game_id} to POST /api/v1/session/launch with client clocks.
func (c *Client) Launch(ctx context.Context, gameID string) (SessionResult, error) {
	return c.LaunchStamped(ctx, gameID, ClientStampNow())
}

// LaunchStamped is Launch with an explicit client stamp.
func (c *Client) LaunchStamped(ctx context.Context, gameID string, stamp ClientStamp) (SessionResult, error) {
	gameID = strings.TrimSpace(gameID)
	if gameID == "" {
		return SessionResult{}, fmt.Errorf("game id is empty")
	}
	return c.launchStamped(ctx, gameID, nil, false, stamp)
}

// LaunchLoaded is LaunchStamped for the menu: a computer that needs a command
// to read its tape or disk has it typed by the host.
func (c *Client) LaunchLoaded(ctx context.Context, gameID string, stamp ClientStamp) (SessionResult, error) {
	gameID = strings.TrimSpace(gameID)
	if gameID == "" {
		return SessionResult{}, fmt.Errorf("game id is empty")
	}
	return c.launchStamped(ctx, gameID, nil, true, stamp)
}

func (c *Client) directMediaHTTP() *http.Client {
	client := *c.launchHTTP
	client.Timeout = max(client.Timeout, 5*time.Minute)
	return &client
}

func (c *Client) launchStamped(ctx context.Context, gameID string, nds *protocol.NDSSelection, load bool, stamp ClientStamp) (SessionResult, error) {
	payload, err := json.Marshal(struct {
		GameID string                 `json:"game_id"`
		NDS    *protocol.NDSSelection `json:"nds,omitempty"`
		Load   bool                   `json:"load,omitempty"`
	}{GameID: gameID, NDS: nds, Load: load})
	if err != nil {
		return SessionResult{}, err
	}
	client := c.launchHTTP
	if strings.HasPrefix(gameID, string(protocol.DreamcastPlatform)+"-") {
		// A client that did not prepare the disc has it copied by the launch.
		disc := *client
		disc.Timeout = discPrepareTimeout + 5*time.Minute
		client = &disc
	} else if nds != nil || strings.HasPrefix(gameID, string(protocol.PceCDPlatform)+"-") || strings.HasPrefix(gameID, string(protocol.MegaCDPlatform)+"-") ||
		strings.HasPrefix(gameID, string(protocol.NeoGeoPlatform)+"-") || strings.HasPrefix(gameID, string(protocol.PsxPlatform)+"-") ||
		strings.HasPrefix(gameID, string(protocol.N64Platform)+"-") || strings.HasPrefix(gameID, string(protocol.ArcadePlatform)+"-") || strings.HasPrefix(gameID, string(protocol.Model3Platform)+"-") {
		client = c.directMediaHTTP()
	} else if strings.HasPrefix(gameID, coreEntryIDPrefix) {
		diskClient := *client
		diskClient.Timeout = max(diskClient.Timeout, diskLaunchTimeout)
		client = &diskClient
	}
	return c.mutateSession(ctx, http.MethodPost, "/api/v1/session/launch", bytes.NewReader(payload), client, stamp, "launch", "active")
}

// discPrepareTimeout is longer than the host's own limit for one disc.
const discPrepareTimeout = 21 * time.Minute

// NeedsDiscPreparation reports a game whose disc or hard disk the host copies
// to the kit before the core loads.
func (g Game) NeedsDiscPreparation() bool {
	if g.HasHardDisk() {
		return true
	}
	for _, m := range g.Media {
		if m.Unit == protocol.AtapiCdUnit && m.Role == protocol.CDRole {
			return true
		}
	}
	switch protocol.System(g.System) {
	case protocol.PsxPlatform, protocol.AmigaCD32Platform, protocol.DreamcastPlatform, protocol.MegaCDPlatform, protocol.PceCDPlatform:
		return true
	}
	return false
}

// HasHardDisk reports a core entry with a hard disk image.
func (g Game) HasHardDisk() bool {
	for _, m := range g.Media {
		if m.Unit == protocol.AtaDiskUnit && m.Role == protocol.HardDiskRole {
			return true
		}
	}
	return false
}

// PrepareDisc copies a game's disc or hard disk to the kit and returns once a
// launch can use it. The running core and the menu stay as they are.
func (c *Client) PrepareDisc(ctx context.Context, gameID string) error {
	client := *c.launchHTTP
	client.Timeout = discPrepareTimeout
	if strings.HasPrefix(gameID, coreEntryIDPrefix) {
		client.Timeout = diskLaunchTimeout
	}
	return c.doJSONWith(ctx, &client, http.MethodPost, "/api/v1/session/disc", map[string]string{"game_id": gameID}, nil, http.StatusNoContent)
}

// DiscProgress is how much of a game's disc or hard disk has been copied. GameID is empty
// when no copy is running.
type DiscProgress struct {
	GameID     string `json:"game_id"`
	DoneBytes  int64  `json:"done_bytes"`
	TotalBytes int64  `json:"total_bytes"`
}

// DiscProgress reads the copy that is running on the host.
func (c *Client) DiscProgress(ctx context.Context) (DiscProgress, error) {
	var progress DiscProgress
	err := c.doJSON(ctx, http.MethodGet, "/api/v1/session/disc", nil, &progress)
	return progress, err
}

// LoadDevelopmentRBF posts a bounded application/octet-stream body to
// POST /api/v1/session/development-rbf. Content-Length is required.
func (c *Client) LoadDevelopmentRBF(ctx context.Context, size int64, content io.Reader) (SessionResult, error) {
	return c.LoadDevelopmentRBFStamped(ctx, size, content, ClientStampNow())
}

// LoadDevelopmentRBFStamped is LoadDevelopmentRBF with an explicit client stamp.
func (c *Client) LoadDevelopmentRBFStamped(ctx context.Context, size int64, content io.Reader, stamp ClientStamp) (SessionResult, error) {
	if size < 1 {
		return SessionResult{}, fmt.Errorf("development RBF is empty")
	}
	if size > protocol.MaxDevelopmentRBFBytes {
		return SessionResult{}, fmt.Errorf("development RBF exceeds %d bytes", protocol.MaxDevelopmentRBFBytes)
	}
	if content == nil {
		return SessionResult{}, fmt.Errorf("development RBF input is invalid")
	}
	req, err := c.NewRequest(ctx, http.MethodPost, "/api/v1/session/development-rbf", content)
	if err != nil {
		return SessionResult{}, err
	}
	req.ContentLength = size
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Accept", "application/json")
	applyClientStamp(req, stamp)
	return c.doSessionMutation(req, c.launchHTTP, "development RBF", "active")
}

// Stop posts an empty body to POST /api/v1/session/stop with client clocks.
// An empty body is the explicit user Stop: idle cleanup releases the kit lease.
func (c *Client) Stop(ctx context.Context) (SessionResult, error) {
	return c.StopStamped(ctx, ClientStampNow())
}

// StopStamped is Stop with an explicit client stamp.
func (c *Client) StopStamped(ctx context.Context, stamp ClientStamp) (SessionResult, error) {
	return c.mutateSession(ctx, http.MethodPost, "/api/v1/session/stop", http.NoBody, c.knownStopHTTP(), stamp, "stop", "idle")
}

// StopExpectedStamped stops only the package play captured by expected. Host
// session IDs alone persist across launches, so the full play identity is sent.
func (c *Client) StopExpectedStamped(ctx context.Context, expected SessionResult, stamp ClientStamp) (SessionResult, error) {
	return c.stopExpectedStamped(ctx, expected, stamp, false)
}

// StopRetainLeaseExpected is the same bound action with sofa Soft-stop's lease
// behavior. A stale view cannot silently select a newer foreground play.
func (c *Client) StopRetainLeaseExpected(ctx context.Context, expected SessionResult, stamp ClientStamp) (SessionResult, error) {
	return c.stopExpectedStamped(ctx, expected, stamp, true)
}

func (c *Client) stopExpectedStamped(ctx context.Context, expected SessionResult, stamp ClientStamp, retainLease bool) (SessionResult, error) {
	if strings.TrimSpace(expected.ID) == "" || (expected.GameID != "" && protocol.ValidateGameID(expected.GameID) != nil) || strings.TrimSpace(expected.Target) == "" ||
		expected.CorePackage == nil || protocol.ValidateDigest(expected.CorePackage.PackageID) != nil || expected.CorePackage.Generation == 0 {
		return SessionResult{}, fmt.Errorf("the displayed session identity is unavailable; refresh before stopping")
	}
	payload, err := json.Marshal(map[string]any{
		"retain_lease": retainLease,
		"expected_session": map[string]any{
			"id": expected.ID, "game_id": expected.GameID, "target": expected.Target, "target_id": expected.TargetID,
			"package_id": expected.CorePackage.PackageID, "generation": expected.CorePackage.Generation, "flight_id": expected.FlightID,
		},
	})
	if err != nil {
		return SessionResult{}, err
	}
	return c.mutateSession(ctx, http.MethodPost, "/api/v1/session/stop", bytes.NewReader(payload), c.stopHTTPForSession(expected), stamp, "stop", "idle")
}

// StopIdentityStamped is the explicit release for a play that has no package
// generation. Session ids persist across launches, so the launch flight is
// required and a stale flight cannot stop the replacement.
func (c *Client) StopIdentityStamped(ctx context.Context, expected SessionResult, stamp ClientStamp) (SessionResult, error) {
	if strings.TrimSpace(expected.ID) == "" || strings.TrimSpace(expected.FlightID) == "" || protocol.ValidateGameID(expected.GameID) != nil {
		return SessionResult{}, fmt.Errorf("the displayed session identity is unavailable; refresh before stopping")
	}
	if expected.CorePackage != nil && expected.CorePackage.PackageID != "" && expected.CorePackage.Generation != 0 {
		return c.StopExpectedStamped(ctx, expected, stamp)
	}
	payload, err := json.Marshal(map[string]any{
		"retain_lease": false,
		"expected_session": map[string]any{
			"id": expected.ID, "game_id": expected.GameID, "target": expected.Target, "target_id": expected.TargetID,
			"flight_id": expected.FlightID,
		},
	})
	if err != nil {
		return SessionResult{}, err
	}
	return c.mutateSession(ctx, http.MethodPost, "/api/v1/session/stop", bytes.NewReader(payload), c.stopHTTPForSession(expected), stamp, "stop", "idle")
}

// StopRetainLease is the sofa Soft-stop. retain_lease asks idle cleanup to
// keep the kit lease. Stamps stay on the existing client-clock headers.
func (c *Client) StopRetainLease(ctx context.Context, stamp ClientStamp) (SessionResult, error) {
	return c.mutateSession(ctx, http.MethodPost, "/api/v1/session/stop", bytes.NewReader([]byte(`{"retain_lease":true}`)), c.knownStopHTTP(), stamp, "stop", "idle")
}

// ReleaseIdleGrants drops idle retained grants without stopping a play that
// survived Soft-stop. The response may stay active when another play remains.
func (c *Client) ReleaseIdleGrants(ctx context.Context, stamp ClientStamp) (SessionResult, error) {
	return c.mutateSession(ctx, http.MethodPost, "/api/v1/session/stop", bytes.NewReader([]byte(`{"release_idle":true}`)), c.stopHTTP, stamp, "release", "")
}

func (c *Client) mutateSession(ctx context.Context, method, path string, body io.Reader, httpClient *http.Client, stamp ClientStamp, label, expectedState string) (SessionResult, error) {
	req, err := c.NewRequest(ctx, method, path, body)
	if err != nil {
		return SessionResult{}, err
	}
	if body != http.NoBody {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	applyClientStamp(req, stamp)
	return c.doSessionMutation(req, httpClient, label, expectedState)
}

func (c *Client) doSessionMutation(req *http.Request, httpClient *http.Client, label, expectedState string) (SessionResult, error) {
	order := c.beginSessionObservation()
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return SessionResult{}, err
	}
	defer resp.Body.Close()
	body, err := ReadResponseBody(resp, maxResponseBytes)
	if err != nil {
		return SessionResult{HTTPStatus: resp.StatusCode}, err
	}
	result, err := DecodeSession(resp.StatusCode, body)
	if err != nil {
		return result, fmt.Errorf("%s response: %w", label, err)
	}
	c.recordSessionMutation(order, result)
	if result.ErrorCode != "" {
		return result, nil
	}
	if expectedState != "" && result.State != expectedState {
		return result, fmt.Errorf("%s response: expected %s session, got %q", label, expectedState, result.State)
	}
	return result, nil
}

// Health loads GET /api/v1/health. HTTP 200 while the host process is up.
func (c *Client) Health(ctx context.Context) (HealthResult, error) {
	var wire struct {
		Ready  bool `json:"ready"`
		Target struct {
			Reachable  bool             `json:"reachable"`
			Ready      bool             `json:"ready"`
			Connection TargetConnection `json:"connection"`
		} `json:"target"`
	}
	if err := c.getJSON(ctx, "/api/v1/health", &wire); err != nil {
		return HealthResult{}, err
	}
	return HealthResult{
		Ready:           wire.Ready,
		TargetReachable: wire.Target.Reachable,
		TargetReady:     wire.Target.Ready,
		Connection:      wire.Target.Connection,
	}, nil
}

// Status loads GET /api/v1/status. HTTP 503 TARGET_UNAVAILABLE is kit-down,
// not a host-process failure.
func (c *Client) Status(ctx context.Context) (TargetStatus, error) {
	req, err := c.NewRequest(ctx, http.MethodGet, "/api/v1/status", http.NoBody)
	if err != nil {
		return TargetStatus{}, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return TargetStatus{}, err
	}
	defer resp.Body.Close()
	body, err := ReadResponseBody(resp, maxResponseBytes)
	if err != nil {
		return TargetStatus{HTTPStatus: resp.StatusCode}, err
	}
	result := TargetStatus{HTTPStatus: resp.StatusCode}
	var wire struct {
		State  string  `json:"state"`
		GameID *string `json:"game_id"`
		System *string `json:"system"`
		Core   *string `json:"core"`
		Error  *struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
		Connection TargetConnection `json:"connection"`
	}
	_ = json.Unmarshal(body, &wire)
	result.State = strings.TrimSpace(wire.State)
	result.Connection = wire.Connection
	if wire.GameID != nil {
		result.GameID = strings.TrimSpace(*wire.GameID)
	}
	if wire.System != nil {
		result.System = strings.TrimSpace(*wire.System)
	}
	if wire.Core != nil {
		result.Core = strings.TrimSpace(*wire.Core)
	}
	if wire.Error != nil {
		result.ErrorCode = strings.TrimSpace(wire.Error.Code)
		result.ErrorMessage = strings.TrimSpace(wire.Error.Message)
	}
	if resp.StatusCode == http.StatusServiceUnavailable && result.ErrorCode == "TARGET_UNAVAILABLE" {
		result.Unavailable = true
		return result, nil
	}
	if resp.StatusCode != http.StatusOK {
		if result.ErrorCode != "" {
			return result, fmt.Errorf("host API %d %s: %s", resp.StatusCode, result.ErrorCode, result.ErrorMessage)
		}
		return result, APIStatusError(resp.StatusCode, body)
	}
	return result, nil
}

// SessionInput loads GET /api/v1/session/input.
func (c *Client) SessionInput(ctx context.Context) (SessionInput, error) {
	var result SessionInput
	if err := c.getJSON(ctx, "/api/v1/session/input", &result); err != nil {
		return SessionInput{}, err
	}
	return result, nil
}

// AttachInput posts an empty body to POST /api/v1/session/input/attach.
func (c *Client) AttachInput(ctx context.Context) (SessionResult, error) {
	return c.postSessionInput(ctx, "/api/v1/session/input/attach")
}

// DetachInput posts an empty body to POST /api/v1/session/input/detach.
func (c *Client) DetachInput(ctx context.Context) (SessionResult, error) {
	return c.postSessionInput(ctx, "/api/v1/session/input/detach")
}

func (c *Client) postSessionInput(ctx context.Context, path string) (SessionResult, error) {
	req, err := c.NewRequest(ctx, http.MethodPost, path, http.NoBody)
	if err != nil {
		return SessionResult{}, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return SessionResult{}, err
	}
	defer resp.Body.Close()
	body, err := ReadResponseBody(resp, maxResponseBytes)
	if err != nil {
		return SessionResult{HTTPStatus: resp.StatusCode}, err
	}
	result, err := DecodeSession(resp.StatusCode, body)
	if err != nil {
		return result, fmt.Errorf("input response: %w", err)
	}
	if result.ErrorCode != "" {
		return result, nil
	}
	if resp.StatusCode != http.StatusOK {
		return result, APIStatusError(resp.StatusCode, body)
	}
	if !validSessionState(result.State) {
		return result, fmt.Errorf("input response: invalid session state %q", result.State)
	}
	return result, nil
}

func (c *Client) getJSON(ctx context.Context, path string, dest any) error {
	return c.doJSON(ctx, http.MethodGet, path, nil, dest)
}

func (c *Client) mutateJSON(ctx context.Context, method, path string, dest any) error {
	return c.doJSON(ctx, method, path, nil, dest)
}

func (c *Client) doJSON(ctx context.Context, method, path string, payload any, dest any) error {
	return c.doJSONStatuses(ctx, method, path, payload, dest, http.StatusOK)
}

// doJSONStatuses is doJSON for a route whose success is 200 or another
// explicit status. Callers list only the statuses that route documents.
func (c *Client) doJSONStatuses(ctx context.Context, method, path string, payload any, dest any, statuses ...int) error {
	return c.doJSONWith(ctx, c.httpClient, method, path, payload, dest, statuses...)
}

// doJSONWith is doJSONStatuses through httpClient, for a route that answers
// slower than the ordinary timeout allows.
func (c *Client) doJSONWith(ctx context.Context, httpClient *http.Client, method, path string, payload any, dest any, statuses ...int) error {
	var bodyReader io.Reader = http.NoBody
	if payload != nil {
		data, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		bodyReader = bytes.NewReader(data)
	}
	req, err := c.NewRequest(ctx, method, path, bodyReader)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := ReadResponseBody(resp, maxResponseBytes)
	if err != nil {
		return err
	}
	allowed := false
	for _, status := range statuses {
		if resp.StatusCode == status {
			allowed = true
			break
		}
	}
	if !allowed {
		return APIStatusError(resp.StatusCode, body)
	}
	if dest == nil || len(bytes.TrimSpace(body)) == 0 {
		return nil
	}
	if err := json.Unmarshal(body, dest); err != nil {
		return fmt.Errorf("decode %s: %w", path, err)
	}
	return nil
}

func imageContentType(value string) bool {
	return strings.HasPrefix(ContentTypeMain(value), "image/")
}

func videoContentType(value string) bool {
	switch ContentTypeMain(value) {
	case "video/mp4", "video/webm", "video/x-m4v", "video/quicktime":
		return true
	default:
		return false
	}
}

// ContentTypeMain returns the lowercase media type without parameters.
func ContentTypeMain(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	if i := strings.Index(value, ";"); i >= 0 {
		value = strings.TrimSpace(value[:i])
	}
	return value
}

func sniffVideoMIME(header []byte) string {
	if len(header) >= 12 && string(header[4:8]) == "ftyp" {
		return "video/mp4"
	}
	if len(header) >= 4 && header[0] == 0x1A && header[1] == 0x45 && header[2] == 0xDF && header[3] == 0xA3 {
		return "video/webm"
	}
	return ""
}
