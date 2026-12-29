package hostclient

import (
	"context"
	"net/http"
	"net/url"
	"strings"
)

// LibraryScanRoot describes one configured root's progress and counts from
// GET/POST /api/v1/library/scan.
type LibraryScanRoot struct {
	RootID       string `json:"root_id"`
	System       string `json:"system"`
	State        string `json:"state"`
	Checked      int    `json:"checked"`
	Games        int    `json:"games"`
	Added        int    `json:"added"`
	Updated      int    `json:"updated"`
	Unchanged    int    `json:"unchanged"`
	Invalid      int    `json:"invalid"`
	Missing      int    `json:"missing"`
	Unrecognised int    `json:"unrecognised"`
	Offline      bool   `json:"offline,omitempty"`
	Reason       string `json:"reason,omitempty"`
}

// LibraryScanStatus describes the active or most recent library scan.
type LibraryScanStatus struct {
	Generation  int64             `json:"generation"`
	Running     bool              `json:"running"`
	StartedAt   string            `json:"started_at,omitempty"`
	CompletedAt string            `json:"completed_at,omitempty"`
	Error       string            `json:"error,omitempty"`
	Roots       []LibraryScanRoot `json:"roots"`
	// LibraryRevision moves whenever the games the library lists change.
	LibraryRevision int64 `json:"library_revision"`
}

// LibraryFolderSuggestion describes a host-discovered folder suggestion for a
// computer family or console platform.
type LibraryFolderSuggestion struct {
	System       string `json:"system"`
	Label        string `json:"label"`
	Path         string `json:"path"`
	RelPath      string `json:"rel_path"`
	GameCount    int    `json:"game_count"`
	AlreadyAdded bool   `json:"already_added"`
}

func normalizeLibraryScanStatus(status LibraryScanStatus) LibraryScanStatus {
	if status.Roots == nil {
		status.Roots = []LibraryScanRoot{}
	}
	return status
}

// StartLibraryScan calls POST /api/v1/library/scan to start or attach to an
// asynchronous scan of configured library roots.
func (c *Client) StartLibraryScan(ctx context.Context) (LibraryScanStatus, error) {
	var result LibraryScanStatus
	if err := c.doJSONStatuses(ctx, http.MethodPost, "/api/v1/library/scan", nil, &result, http.StatusOK, http.StatusAccepted); err != nil {
		return LibraryScanStatus{}, err
	}
	return normalizeLibraryScanStatus(result), nil
}

// StartLibraryRootScan calls POST /api/v1/library/scan?root_id=<id> to scan
// one configured library root.
func (c *Client) StartLibraryRootScan(ctx context.Context, rootID string) (LibraryScanStatus, error) {
	values := url.Values{}
	values.Set("root_id", rootID)
	var result LibraryScanStatus
	if err := c.doJSONStatuses(ctx, http.MethodPost, "/api/v1/library/scan?"+values.Encode(), nil, &result, http.StatusOK, http.StatusAccepted); err != nil {
		return LibraryScanStatus{}, err
	}
	return normalizeLibraryScanStatus(result), nil
}

// LibraryScanStatus loads GET /api/v1/library/scan.
func (c *Client) LibraryScanStatus(ctx context.Context) (LibraryScanStatus, error) {
	var result LibraryScanStatus
	if err := c.getJSON(ctx, "/api/v1/library/scan", &result); err != nil {
		return LibraryScanStatus{}, err
	}
	return normalizeLibraryScanStatus(result), nil
}

// LibrarySuggestions loads GET /api/v1/library/suggestions with an optional
// system filter.
func (c *Client) LibrarySuggestions(ctx context.Context, system string) ([]LibraryFolderSuggestion, error) {
	path := "/api/v1/library/suggestions"
	if trimmed := strings.TrimSpace(system); trimmed != "" {
		values := url.Values{}
		values.Set("system", trimmed)
		path += "?" + values.Encode()
	}
	var result struct {
		Suggestions []LibraryFolderSuggestion `json:"suggestions"`
	}
	if err := c.getJSON(ctx, path, &result); err != nil {
		return nil, err
	}
	if result.Suggestions == nil {
		result.Suggestions = []LibraryFolderSuggestion{}
	}
	return result.Suggestions, nil
}

// GamesFolderPlan is GET /api/v1/library/folder-plan: the systems one games
// folder holds.
type GamesFolderPlan struct {
	Root     string               `json:"root"`
	Systems  []GamesFolderPlanned `json:"systems"`
	Unplaced int                  `json:"unplaced"`
	// Unknown counts files of a type no system reads; LeftTypes names the
	// commonest types among those and the unplaced ones.
	Unknown   int      `json:"unknown"`
	LeftTypes []string `json:"left_types"`
	TimedOut  bool     `json:"timed_out,omitempty"`
}

// GamesFolderPlanned is one system's folder in a GamesFolderPlan.
type GamesFolderPlanned struct {
	System       string `json:"system"`
	Path         string `json:"path"`
	RelPath      string `json:"rel_path"`
	GameCount    int    `json:"game_count"`
	Loose        bool   `json:"loose"`
	AlreadyAdded bool   `json:"already_added"`
}

// PlanGamesFolder loads GET /api/v1/library/folder-plan for one folder. The
// host lists the folders of a share to plan it, which takes as long as the
// share needs: the host gives up on a share that stops answering, and ctx
// stops it before. PlanFilesSeen follows it.
func (c *Client) PlanGamesFolder(ctx context.Context, root string) (GamesFolderPlan, error) {
	values := url.Values{}
	values.Set("root", root)
	unlimited := *c.launchHTTP
	unlimited.Timeout = 0
	var result GamesFolderPlan
	if err := c.doJSONWith(ctx, &unlimited, http.MethodGet, "/api/v1/library/folder-plan?"+values.Encode(), nil, &result, http.StatusOK); err != nil {
		return GamesFolderPlan{}, err
	}
	if result.Systems == nil {
		result.Systems = []GamesFolderPlanned{}
	}
	return result, nil
}

// PlanFilesSeen loads GET /api/v1/library/folder-plan/progress: how many
// files the plan of root under way has seen so far.
func (c *Client) PlanFilesSeen(ctx context.Context, root string) (int, error) {
	values := url.Values{}
	values.Set("root", root)
	var result struct {
		Files int `json:"files"`
	}
	if err := c.getJSON(ctx, "/api/v1/library/folder-plan/progress?"+values.Encode(), &result); err != nil {
		return 0, err
	}
	return result.Files, nil
}
