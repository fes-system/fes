package misterruntime

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"

	"github.com/fes-system/fes/sources/software/protocol"
)

// CoreOptionsRoot holds what the user chose in each MiSTer port's settings, a
// file per core, as Main_MiSTer keeps config/<core>.CFG.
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
	if !req.Valid() || protocol.ValidateDigest(packageID) != nil || generation == 0 {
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

// CoreOptions reads or changes the running MiSTer port's settings. A change is
// kept for the core's next session.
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
	if err != nil {
		return empty, unavailableError()
	}
	if !coreOptionsResponseMatches(before, b) {
		return empty, protocol.CoreOptionsIdentityError()
	}
	response, options, err := control.CoreOptions(ctx, req, b.PackageID, b.Generation)
	if req.Set != nil {
		r.noteDispatch("set_core_option", err == nil)
	}
	if err != nil {
		return empty, unavailableError()
	}
	if !response.OK || response.Error != nil {
		return empty, mapProtocol2Error(response.Error)
	}
	if !coreOptionsResponseMatches(response, b) {
		return empty, unavailableError()
	}
	if req.Set == nil {
		return options, nil
	}
	for _, option := range options.Options {
		if option.ID != req.Set.ID {
			continue
		}
		if err := r.saveCoreOption(before.ActivePackage.Descriptor.Core.ID, option); err != nil {
			return empty, &protocol.APIError{Code: protocol.CodeInternal, Message: "the setting is active but could not be saved", Phase: "storage", Cause: err}
		}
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

func (r *Runtime) coreOptionsPath(coreID string) (string, error) {
	if r.coreOptionsRoot == "" || !coreOptionsFileID.MatchString(coreID) {
		return "", errors.New("no place to keep this core's settings")
	}
	return filepath.Join(r.coreOptionsRoot, coreID+".json"), nil
}

func (r *Runtime) savedCoreOptions(coreID string) ([]savedCoreOption, error) {
	path, err := r.coreOptionsPath(coreID)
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

// saveCoreOption keeps option's value. The core's own default, value 0, needs
// no record.
func (r *Runtime) saveCoreOption(coreID string, option protocol.CoreOption) error {
	path, err := r.coreOptionsPath(coreID)
	if err != nil {
		return err
	}
	// An unreadable file is replaced: it holds nothing that can be applied.
	previous, _ := r.savedCoreOptions(coreID)
	saved := make([]savedCoreOption, 0, len(previous)+1)
	for _, entry := range previous {
		if !entry.names(option) {
			saved = append(saved, entry)
		}
	}
	if option.Value != 0 && option.Value < uint(len(option.Values)) {
		saved = append(saved, savedCoreOption{Page: option.Page, Label: option.Label, Value: option.Values[option.Value], Index: option.Value})
	}
	data, err := json.MarshalIndent(saved, "", "\t")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(r.coreOptionsRoot, 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(r.coreOptionsRoot, ".options-*")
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
	directory, err := os.Open(r.coreOptionsRoot)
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
func (r *Runtime) applySavedCoreOptions(ctx context.Context, coreID string, b protocol.DevelopmentMediaBinding) {
	control, ok := r.control.(protocol2CoreOptionsControl)
	if !ok {
		return
	}
	saved, err := r.savedCoreOptions(coreID)
	if err != nil {
		r.record("core_options.unreadable", "warn", map[string]any{"core_id": coreID, "error": err.Error()})
		return
	}
	if len(saved) == 0 {
		return
	}
	tried := make(map[uint]bool)
	refused := false
	response, options, err := control.CoreOptions(ctx, protocol.CoreOptionsRequest{}, b.PackageID, b.Generation)
	for err == nil && response.OK {
		var change *protocol.CoreOptionChange
		for _, option := range options.Options {
			// A greyed setting waits: another saved one may enable it.
			if option.Disabled {
				continue
			}
			for _, entry := range saved {
				value, offered := entry.choice(option)
				if entry.names(option) && offered && value != option.Value && !tried[option.ID] {
					change = &protocol.CoreOptionChange{ID: option.ID, Value: value}
				}
			}
			if change != nil {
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
