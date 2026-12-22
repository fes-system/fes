package misterruntime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"

	"github.com/fes-system/fes/sources/software/protocol"
)

// CoreOptionsRoot holds each port's settings in <core>.json and sparse
// title overrides under <core>/<sha256(game ID)>.json.
const CoreOptionsRoot = CoreDataRoot + "/options"

const maxCoreOptionsFileBytes = 256 << 10

var coreOptionsFileID = regexp.MustCompile(`^[a-z][a-z0-9._-]{0,95}$`)

type protocol2CoreOptionsControl interface {
	protocol2StatusControl
	CoreOptions(context.Context, protocol.CoreOptionsRequest, string, uint64) (Protocol2Response, protocol.CoreOptions, error)
}

// CoreOptions reads the settings the running MiSTer port shows, after making
// the change in req.
func (c *Client) CoreOptions(ctx context.Context, req protocol.CoreOptionsRequest, packageID string, generation uint64) (Protocol2Response, protocol.CoreOptions, error) {
	var options protocol.CoreOptions
	if !req.Valid() || req.GameID != "" || req.Reset || protocol.ValidateDigest(packageID) != nil || generation == 0 {
		return Protocol2Response{}, options, errInvalidRuntimeRequest
	}
	type binding struct {
		Protocol           int    `json:"protocol"`
		Operation          string `json:"operation"`
		ExpectedPackageID  string `json:"expected_package_id"`
		ExpectedGeneration uint64 `json:"expected_generation"`
	}
	var payload any = binding{2, "core_options", packageID, generation}
	if req.Set != nil {
		payload = struct {
			binding
			protocol.CoreOptionChange
		}{binding{2, "set_core_option", packageID, generation}, *req.Set}
	}
	line, _, err := c.callRawTracked(ctx, payload)
	if err != nil {
		return Protocol2Response{}, options, err
	}
	var envelope map[string]json.RawMessage
	if rejectDuplicateJSONNames(line) != nil || json.Unmarshal(line, &envelope) != nil {
		return Protocol2Response{}, options, errInvalidRuntimeResponse
	}
	raw, present := envelope["core_options"]
	if present && json.Unmarshal(raw, &options.Options) != nil {
		return Protocol2Response{}, protocol.CoreOptions{}, errInvalidRuntimeResponse
	}
	delete(envelope, "core_options")
	base, err := json.Marshal(envelope)
	if err != nil {
		return Protocol2Response{}, protocol.CoreOptions{}, err
	}
	response, err := decodeProtocol2Response(base)
	if err != nil {
		return Protocol2Response{}, protocol.CoreOptions{}, err
	}
	if response.OK && !options.Valid() {
		return Protocol2Response{}, protocol.CoreOptions{}, errInvalidRuntimeResponse
	}
	return response, options, nil
}

func coreOptionsResponseMatches(response Protocol2Response, b protocol.DevelopmentMediaBinding) bool {
	if !response.OK || response.Error != nil || response.State != "running_development" || response.Execution != "development" || response.ActivePackage == nil || response.Generation == nil {
		return false
	}
	p := response.ActivePackage
	activation := activationFromProtocol2(p.PackageID, p.Descriptor, response)
	return b.MatchesCoreOptions(protocol.Status{State: protocol.StateActive, Development: true, CorePackage: corePackageStatus(activation)})
}

// A cartridge can change without changing the generation. Only a confirmed
// stream establishes the title. A client cannot supply an arbitrary file key.
type coreOptionGame struct {
	instance, packageID, gameID string
	generation                  uint64
}

func (r *Runtime) activeOptionGame(instance string, b protocol.DevelopmentMediaBinding) string {
	g := r.optionGame
	if g.instance == instance && g.packageID == b.PackageID && g.generation == b.Generation {
		return g.gameID
	}
	return ""
}

// CoreOptions reads or changes the running port's menu under the same lock
// as FileIO. Only the effective choice reaches the existing daemon protocol.
func (r *Runtime) CoreOptions(ctx context.Context, req protocol.CoreOptionsRequest, b protocol.DevelopmentMediaBinding) (protocol.CoreOptions, *protocol.APIError) {
	var empty protocol.CoreOptions
	if !b.Valid() || b.Stream || !req.Valid() {
		return empty, protocol.CoreOptionsRequestError()
	}
	control, ok := r.control.(protocol2CoreOptionsControl)
	if !ok {
		return empty, unsupportedOperationError()
	}
	if err := r.lockComputer(ctx); err != nil {
		return empty, unavailableError()
	}
	defer r.computerMu.Unlock()
	before, err := control.Protocol2Status(ctx)
	if err != nil || before.RuntimeInstance == nil {
		return empty, unavailableError()
	}
	if !coreOptionsResponseMatches(before, b) {
		return empty, protocol.CoreOptionsIdentityError()
	}
	instance, coreID := *before.RuntimeInstance, before.ActivePackage.Descriptor.Core.ID
	gameID := r.activeOptionGame(instance, b)
	if req.GameID != "" && req.GameID != gameID {
		return empty, protocol.CoreOptionsIdentityError()
	}
	query := func(set *protocol.CoreOptionChange) (protocol.CoreOptions, *protocol.APIError) {
		response, options, err := control.CoreOptions(ctx, protocol.CoreOptionsRequest{Set: set}, b.PackageID, b.Generation)
		if set != nil {
			r.noteDispatch("set_core_option", err == nil)
		}
		if err != nil {
			return empty, unavailableError()
		}
		if !response.OK || response.Error != nil {
			return empty, mapProtocol2Error(response.Error)
		}
		if !coreOptionsResponseMatches(response, b) || response.RuntimeInstance == nil ||
			*response.RuntimeInstance != instance || !options.Valid() {
			return empty, unavailableError()
		}
		return options, nil
	}
	options, apiErr := query(nil)
	if apiErr != nil {
		return empty, apiErr
	}
	picks := r.optionPicks(coreID, gameID)
	if req.Set != nil {
		// Check the current menu before updating a shadowed choice, too.
		var selected protocol.CoreOption
		for _, option := range options.Options {
			if option.ID == req.Set.ID {
				selected = option
				break
			}
		}
		if selected.Disabled || req.Set.Value >= uint(len(selected.Values)) {
			return empty, protocol.CoreOptionsRequestError()
		}
		layer := &picks.core
		if req.GameID != "" {
			layer = &picks.game
		}
		*layer = layer.with(selected, req.Set.Value, req.Reset)
		if req.GameID != "" || picks.game.value(selected) == nil {
			value, _ := picks.effective(selected)
			options, apiErr = query(&protocol.CoreOptionChange{ID: selected.ID, Value: value})
			if apiErr != nil {
				return empty, apiErr
			}
		}
		if err := r.saveCoreOptions(coreID, req.GameID, *layer); err != nil {
			return empty, &protocol.APIError{Code: protocol.CodeInternal, Message: "the setting could not be saved", Phase: "storage", Cause: err}
		}
	}
	options.GameID = gameID
	for i, o := range options.Options {
		options.Options[i].CoreValue = picks.core.value(o)
		options.Options[i].GameValue = picks.game.value(o)
	}
	return options, nil
}

// savedCoreOption names a setting by its text, because a later build of a core
// may move it to other status bits. Index tells apart choices of one name.
type savedCoreOption struct {
	Page  string `json:"page,omitempty"`
	Label string `json:"label"`
	Value string `json:"value"`
	Index uint   `json:"index"`
}

func (s savedCoreOption) names(option protocol.CoreOption) bool {
	return s.Page == option.Page && s.Label == option.Label
}

// choice is the saved value's index in option, if it still offers it.
func (s savedCoreOption) choice(option protocol.CoreOption) (uint, bool) {
	if s.Index < uint(len(option.Values)) && option.Values[s.Index] == s.Value {
		return s.Index, true
	}
	for index, value := range option.Values {
		if value == s.Value {
			return uint(index), true
		}
	}
	return 0, false
}

type savedOptions []savedCoreOption

func (saved savedOptions) value(option protocol.CoreOption) *uint {
	for _, entry := range saved {
		if entry.names(option) {
			if value, ok := entry.choice(option); ok {
				return &value
			}
		}
	}
	return nil
}

func (saved savedOptions) with(option protocol.CoreOption, value uint, reset bool) savedOptions {
	updated := make(savedOptions, 0, len(saved)+1)
	for _, entry := range saved {
		if !entry.names(option) {
			updated = append(updated, entry)
		}
	}
	if !reset {
		updated = append(updated, savedCoreOption{Page: option.Page, Label: option.Label, Value: option.Values[value], Index: value})
	}
	return updated
}

type coreOptionPicks struct {
	core, game savedOptions
}

func (p coreOptionPicks) effective(option protocol.CoreOption) (uint, bool) {
	if value := p.game.value(option); value != nil {
		return *value, true
	}
	if value := p.core.value(option); value != nil {
		return *value, true
	}
	return 0, false
}

func (r *Runtime) optionPicks(coreID, gameID string) coreOptionPicks {
	load := func(id string) savedOptions {
		saved, err := r.savedCoreOptions(coreID, id)
		if err != nil {
			r.record("core_options.unreadable", "warn", map[string]any{"core_id": coreID, "error": err.Error()})
		}
		return saved
	}
	p := coreOptionPicks{core: load("")}
	if gameID != "" {
		p.game = load(gameID)
	}
	return p
}

func (r *Runtime) coreOptionsPath(coreID, gameID string) (string, error) {
	if r.coreOptionsRoot == "" || !coreOptionsFileID.MatchString(coreID) {
		return "", errors.New("no place to keep this core's settings")
	}
	if gameID == "" {
		return filepath.Join(r.coreOptionsRoot, coreID+".json"), nil
	}
	if !protocol.ValidMediaGameID(gameID) {
		return "", errors.New("invalid game ID")
	}
	// A valid title ID can already be longer than a single path component.
	sum := sha256.Sum256([]byte(gameID))
	return filepath.Join(r.coreOptionsRoot, coreID, hex.EncodeToString(sum[:])+".json"), nil
}

func (r *Runtime) savedCoreOptions(coreID, gameID string) (savedOptions, error) {
	path, err := r.coreOptionsPath(coreID, gameID)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxCoreOptionsFileBytes {
		return nil, errors.New("core settings file is not usable")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var saved []savedCoreOption
	if err := json.Unmarshal(data, &saved); err != nil {
		return nil, err
	}
	return saved, nil
}

func (r *Runtime) saveCoreOptions(coreID, gameID string, saved savedOptions) error {
	path, err := r.coreOptionsPath(coreID, gameID)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(saved, "", "\t")
	if err != nil {
		return err
	}
	if len(data)+1 > maxCoreOptionsFileBytes {
		return errors.New("core settings file is too large")
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".options-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.Write(append(data, '\n'))
	err = errors.Join(err, file.Sync(), file.Close())
	if err != nil {
		return err
	}
	if err := os.Rename(file.Name(), path); err != nil {
		return err
	}
	directory, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(directory.Sync(), directory.Close())
}

// applySavedCoreOptions gives a MiSTer port the user's settings. Main_MiSTer
// sends them before the first file, so a cartridge starts with them. A setting
// may show only once another is set or the game is loaded, so the list is read
// again after each change, and the caller applies them again after the file.
// The game runs without a setting that could not be applied. The caller holds
// computerMu.
func (r *Runtime) applySavedCoreOptions(ctx context.Context, coreID, instance string, b protocol.DevelopmentMediaBinding, picks coreOptionPicks, switched bool) {
	control, ok := r.control.(protocol2CoreOptionsControl)
	if !ok || !switched && len(picks.core) == 0 && len(picks.game) == 0 {
		return
	}
	menu := protocol.DevelopmentMediaBinding{PackageID: b.PackageID, Generation: b.Generation}
	tried := make(map[uint]bool)
	refused := false
	response, options, err := control.CoreOptions(ctx, protocol.CoreOptionsRequest{}, b.PackageID, b.Generation)
	for err == nil && coreOptionsResponseMatches(response, menu) && response.RuntimeInstance != nil && *response.RuntimeInstance == instance {
		var change *protocol.CoreOptionChange
		for _, option := range options.Options {
			// A greyed setting waits: another saved one may enable it.
			if option.Disabled {
				continue
			}
			// A second file can reuse the same status bits. Replace the
			// previous game's pins with inherited values, including zero.
			if value, pinned := picks.effective(option); (pinned || switched) && value != option.Value && !tried[option.ID] {
				change = &protocol.CoreOptionChange{ID: option.ID, Value: value}
				break
			}
		}
		if change == nil {
			break
		}
		tried[change.ID] = true
		response, options, err = control.CoreOptions(ctx, protocol.CoreOptionsRequest{Set: change}, b.PackageID, b.Generation)
		if err == nil && !response.OK {
			refused = true
			response, options, err = control.CoreOptions(ctx, protocol.CoreOptionsRequest{}, b.PackageID, b.Generation)
		}
	}
	if refused || err != nil || !response.OK {
		r.record("core_options.not_applied", "warn", map[string]any{"core_id": coreID})
	}
}
