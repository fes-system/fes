package fogcastcli

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/protocol"
)

const (
	hostGamesPageLimit     = 200
	hostRecentsLimit       = 50
	hostGamesMaxPages      = 500
	hostGamesMaxRespBytes  = 16 << 20
	hostCommonMaxRespBytes = 1 << 20
)

var libraryScanPollInterval = 100 * time.Millisecond

func hostLibraryAPICommand(name string) bool {
	switch name {
	case "scan", "games", "search", "favorite", "unfavorite", "recents", "health":
		return true
	default:
		return false
	}
}

func runHostLibraryCommand(ctx context.Context, origin string, args []string) commandResult {
	switch args[0] {
	case "scan":
		return scanThroughHostAPI(ctx, origin)
	case "games":
		return listGamesThroughHostAPI(ctx, origin, url.Values{"grouped": {"0"}, "limit": {strconv.Itoa(hostGamesPageLimit)}}, true)
	case "search":
		return listGamesThroughHostAPI(ctx, origin, url.Values{"grouped": {"0"}, "limit": {strconv.Itoa(hostGamesPageLimit)}, "q": {args[1]}}, true)
	case "recents":
		return listGamesThroughHostAPI(ctx, origin, url.Values{"grouped": {"0"}, "collection": {"recents"}, "limit": {strconv.Itoa(hostRecentsLimit)}}, false)
	case "favorite":
		return favoriteThroughHostAPI(ctx, origin, args[1], true)
	case "unfavorite":
		return favoriteThroughHostAPI(ctx, origin, args[1], false)
	case "health":
		return healthThroughHostAPI(ctx, origin)
	default:
		return commandResult{err: errors.New("invalid command"), exit: 2}
	}
}

func doHostLibraryJSON(ctx context.Context, origin, method, path string, maxBytes int64, okStatuses ...int) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, method, origin+path, nil)
	if err != nil {
		return nil, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "FogCast API request is invalid", Phase: "request"}
	}
	request.Header.Set("Accept", "application/json")
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return errors.New("redirects are not accepted")
	}}
	if method == http.MethodGet {
		client.Timeout = 2 * time.Minute
	}
	response, err := client.Do(request)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, err
		}
		return nil, &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "running FogCast host API is unavailable", Phase: "request"}
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, maxBytes))
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, err
		}
		return nil, &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "FogCast host API response is unavailable", Phase: "request"}
	}
	for _, want := range okStatuses {
		if response.StatusCode == want {
			return body, nil
		}
	}
	return nil, decodeHostAPIError(body)
}

func decodeHostAPIError(body []byte) error {
	var envelope protocol.ErrorEnvelope
	if json.Unmarshal(body, &envelope) == nil && envelope.Error.Code != "" {
		if envelope.Error.Code == "GAME_NOT_FOUND" {
			envelope.Error.Code = protocol.CodeROMNotFound
		}
		return &envelope.Error
	}
	return &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "FogCast host API request failed", Phase: "request"}
}

func scanThroughHostAPI(ctx context.Context, origin string) commandResult {
	body, err := doHostLibraryJSON(ctx, origin, http.MethodPost, "/api/v1/library/scan", hostCommonMaxRespBytes, http.StatusOK, http.StatusAccepted)
	if err != nil {
		return commandResult{err: err, exit: 1}
	}
	var status fogcast.LibraryScanStatus
	if json.Unmarshal(body, &status) != nil {
		return commandResult{err: &protocol.APIError{Code: protocol.CodeInternal, Message: "FogCast host returned an invalid scan status", Phase: "scan"}, exit: 1}
	}
	for status.Running {
		timer := time.NewTimer(libraryScanPollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return commandResult{err: ctx.Err(), exit: 1}
		case <-timer.C:
		}
		body, err = doHostLibraryJSON(ctx, origin, http.MethodGet, "/api/v1/library/scan", hostCommonMaxRespBytes, http.StatusOK)
		if err != nil {
			return commandResult{err: err, exit: 1}
		}
		status = fogcast.LibraryScanStatus{}
		if json.Unmarshal(body, &status) != nil {
			return commandResult{err: &protocol.APIError{Code: protocol.CodeInternal, Message: "FogCast host returned an invalid scan status", Phase: "scan"}, exit: 1}
		}
	}
	if status.Error != "" {
		return commandResult{err: &protocol.APIError{Code: protocol.CodeInternal, Message: "library scan failed", Phase: "scan"}, exit: 1}
	}
	result := scanResult{Roots: make([]rootResult, 0, len(status.Roots))}
	for _, root := range status.Roots {
		result.Roots = append(result.Roots, rootResult{
			RootID: root.RootID, System: root.System, Added: root.Added, Updated: root.Updated,
			Unchanged: root.Unchanged, Invalid: root.Invalid, Missing: root.Missing, Offline: root.Offline,
		})
	}
	return commandResult{jsonValue: result, human: func(output io.Writer) error { return writeHumanScan(output, result) }}
}

type hostGameEntry struct {
	ID              string              `json:"id"`
	Title           string              `json:"title"`
	System          protocol.System     `json:"system"`
	LibraryID       string              `json:"library_id"`
	State           catalog.SourceState `json:"state"`
	RootOnline      bool                `json:"root_online"`
	ContentCached   bool                `json:"content_cached"`
	ContentPrepared bool                `json:"content_prepared"`
}

type hostGamesResponse struct {
	Games      []hostGameEntry `json:"games"`
	NextCursor string          `json:"next_cursor"`
}

func listGamesThroughHostAPI(ctx context.Context, origin string, baseQuery url.Values, paginate bool) commandResult {
	var collected []gameResult
	seenCursors := make(map[string]bool)
	cursor := ""
	for page := 0; page < hostGamesMaxPages; page++ {
		query := make(url.Values, len(baseQuery)+1)
		for k, v := range baseQuery {
			query[k] = append([]string(nil), v...)
		}
		if cursor != "" {
			query.Set("cursor", cursor)
		}
		body, err := doHostLibraryJSON(ctx, origin, http.MethodGet, "/api/v1/games?"+query.Encode(), hostGamesMaxRespBytes, http.StatusOK)
		if err != nil {
			return commandResult{err: err, exit: 1}
		}
		var resp hostGamesResponse
		if json.Unmarshal(body, &resp) != nil {
			return commandResult{err: &protocol.APIError{Code: protocol.CodeInternal, Message: "FogCast host returned an invalid games response", Phase: "games"}, exit: 1}
		}
		for _, g := range resp.Games {
			collected = append(collected, gameResult{
				ID: g.ID, Title: g.Title, System: g.System, LibraryID: g.LibraryID,
				State: g.State, RootOnline: g.RootOnline, ContentCached: g.ContentCached || g.ContentPrepared,
			})
		}
		if !paginate || resp.NextCursor == "" {
			result := sortGamesResult(collected)
			return commandResult{jsonValue: result, human: func(output io.Writer) error { return writeHumanGames(output, result) }}
		}
		if seenCursors[resp.NextCursor] {
			return commandResult{err: &protocol.APIError{Code: protocol.CodeInternal, Message: "FogCast host returned a repeated games cursor", Phase: "games"}, exit: 1}
		}
		seenCursors[resp.NextCursor] = true
		cursor = resp.NextCursor
	}
	return commandResult{err: &protocol.APIError{Code: protocol.CodeInternal, Message: "FogCast host games pagination exceeded limit", Phase: "games"}, exit: 1}
}

func favoriteThroughHostAPI(ctx context.Context, origin, id string, favorite bool) commandResult {
	if id == "" || strings.Contains(id, "/") || protocol.ValidateGameID(id) != nil {
		return commandResult{err: &protocol.APIError{Code: protocol.CodeBadRequest, Message: "game ID is invalid", Phase: "request"}, exit: 1}
	}
	method := http.MethodDelete
	if favorite {
		method = http.MethodPut
	}
	body, err := doHostLibraryJSON(ctx, origin, method, "/api/v1/library/favorites/"+url.PathEscape(id), hostCommonMaxRespBytes, http.StatusOK)
	if err != nil {
		return commandResult{err: err, exit: 1}
	}
	var resp struct {
		ID       string `json:"id"`
		Favorite bool   `json:"favorite"`
	}
	if json.Unmarshal(body, &resp) != nil || resp.ID != id {
		return commandResult{err: &protocol.APIError{Code: protocol.CodeInternal, Message: "FogCast host returned an invalid favorite response", Phase: "favorite"}, exit: 1}
	}
	return commandResult{jsonValue: map[string]any{"id": resp.ID, "favorite": resp.Favorite}}
}

func healthThroughHostAPI(ctx context.Context, origin string) commandResult {
	body, err := doHostLibraryJSON(ctx, origin, http.MethodGet, "/api/v1/health", hostCommonMaxRespBytes, http.StatusOK)
	if err != nil {
		return commandResult{err: err, exit: 1}
	}
	var resp struct {
		Ready  bool `json:"ready"`
		Target struct {
			Reachable  bool                `json:"reachable"`
			Ready      bool                `json:"ready"`
			APIVersion string              `json:"api_version"`
			Artifacts  *protocol.Artifacts `json:"artifacts"`
			Software   *protocol.Identity  `json:"software"`
		} `json:"target"`
	}
	if json.Unmarshal(body, &resp) != nil || !resp.Ready {
		return commandResult{err: &protocol.APIError{Code: protocol.CodeInternal, Message: "FogCast host returned an invalid health response", Phase: "health"}, exit: 1}
	}
	if !resp.Target.Reachable {
		return commandResult{err: &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "MiSTer is unavailable", Phase: "health"}, exit: 1}
	}
	health := protocol.Health{
		Ready:      resp.Target.Ready,
		APIVersion: resp.Target.APIVersion,
		Artifacts:  resp.Target.Artifacts,
		Software:   resp.Target.Software,
	}
	exit := 0
	if !health.Ready {
		exit = 1
	}
	return commandResult{jsonValue: health, exit: exit, human: func(output io.Writer) error {
		if health.Ready {
			_, err := io.WriteString(output, "ready\n")
			return err
		}
		_, err := io.WriteString(output, "not ready\n")
		return err
	}}
}
