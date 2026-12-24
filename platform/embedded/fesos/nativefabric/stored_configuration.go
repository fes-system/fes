// SPDX-License-Identifier: GPL-3.0-or-later
package nativefabric

import (
	"bytes"
	"errors"
	"io"
	"sync"

	"github.com/fes-system/fes/platform/embedded/fesos/packagestore"
	"github.com/fes-system/fes/platform/embedded/fesos/sdcontrol"
)

// StoredConfigurationPlan binds one retained selection to its validated program
// and immutable boot source before its store is contained. It supplies no hardware permission or
// general runtime compatibility admission. Keep the plan, any returned transfer
// and the platform reservation until reboot on an uncertain outcome.
type StoredConfigurationPlan struct {
	state *storedConfigurationPlan
}

// Copies of the public handle share the same consumption and retention state.
type storedConfigurationPlan struct {
	mu                     sync.Mutex
	consumed               bool
	v                      *HPSContextVerifier
	program                *selectedProgram
	selection              *packagestore.Selection
	control, configuration []byte
	payload                []byte
	payloadDigest          [32]byte
	payloadValidated       bool
	region                 *Region
}

// PreflightStoredConfiguration checks only privately retained bytes and compiled
// maps. It performs no firmware call, filesystem read, reservation or SD stop.
// Rejection therefore leaves storage usable. Success freezes the maps and
// payload; a fresh secure ownership check is still required after containment.
func (v *HPSContextVerifier) PreflightStoredConfiguration(control, configuration []byte, selection *packagestore.Selection) (*StoredConfigurationPlan, error) {
	m, err := v.configurationMap(configuration)
	if err != nil {
		return nil, err
	}
	if _, err = v.checkedControlMap(control); err != nil {
		return nil, err
	}
	inspection := selection.Inspection()
	d, id := inspection.Descriptor, v.Identity()
	if inspection.PackageID != id.PackageID || (d.Format != 2 && d.Format != 6) || d.Core.ID != id.CoreID ||
		d.Target.Platform != id.Platform || d.Target.Device != id.Device || d.Target.ProgrammingProfile != id.ProgrammingProfile ||
		d.ABI.ID != id.ABI || d.ABI.Major != int64(id.Major) || d.ABI.Minor != int64(id.Minor) ||
		d.Build.ID != id.BuildID || d.Payload.Size != int64(m.CoreSize) || d.Payload.SHA256 != m.CoreSHA256 {
		return nil, errors.New("native fabric: retained package differs from compiled cold source")
	}
	data, err := io.ReadAll(io.LimitReader(selection.Archive().Payload(), int64(m.CoreSize)+1))
	if err != nil {
		return nil, err
	}
	if err := checkConfigurationBytes(m, data); err != nil {
		return nil, err
	}
	digest, ok := decodeSHA256Hex(m.CoreSHA256)
	return &StoredConfigurationPlan{state: &storedConfigurationPlan{v: v, selection: selection, control: bytes.Clone(control),
		configuration: bytes.Clone(configuration), payload: data, payloadDigest: digest, payloadValidated: ok}}, nil
}

// NewTransfer consumes the plan once, including on failure. Only a current
// handoff for its exact selection may reach the live cold ownership checks and
// DMA reservation. No filesystem handle is used and neither device is released.
func (p *StoredConfigurationPlan) NewTransfer(handoff *packagestore.Handoff, reserve func([]byte) (*Region, error)) (*ConfigurationTransfer, HPSBootObservation, error) {
	return p.newTransfer(handoff, reserve, false, nil)
}

// NewReconfigurationTransfer consumes a fresh plan after this verifier's own
// successful computer return. It never resumes storage or treats the older SD
// receipt as live FPGA authority. Secure rearming still checks the captured program.
func (p *StoredConfigurationPlan) NewReconfigurationTransfer(handoff *packagestore.Handoff, reserve func([]byte) (*Region, error)) (*ConfigurationTransfer, HPSBootObservation, error) {
	return p.newTransfer(handoff, reserve, true, nil)
}

func (plan *StoredConfigurationPlan) newTransfer(handoff *packagestore.Handoff, reserve func([]byte) (*Region, error), rearm bool, menu *MenuSession) (*ConfigurationTransfer, HPSBootObservation, error) {
	if plan == nil || plan.state == nil {
		return nil, HPSBootObservation{}, errors.New("native fabric: retained configuration plan missing")
	}
	p := plan.state
	p.mu.Lock()
	if p.consumed || p.v == nil || p.selection == nil {
		p.mu.Unlock()
		return nil, HPSBootObservation{}, errors.New("native fabric: retained configuration plan invalid or consumed")
	}
	p.consumed = true
	p.mu.Unlock()
	if reserve == nil {
		return nil, HPSBootObservation{}, errors.New("native fabric: retained configuration reservation missing")
	}
	var selection *packagestore.Selection
	var err error
	if menu != nil {
		if handoff.Receipt().Shared {
			if !handoff.SameStore(menu.storage) {
				return nil, HPSBootObservation{}, errors.New("native fabric: storage handoff differs from menu store")
			}
			selection, err = handoff.Selection()
		} else {
			selection, err = handoff.SelectionAfterReturn(menu.storage, menu.returned.After.Owner, menu.returned.After.Generation)
		}
	} else {
		selection, err = handoff.Selection()
	}
	if err != nil {
		return nil, HPSBootObservation{}, err
	}
	if selection != p.selection {
		return nil, HPSBootObservation{}, errors.New("native fabric: storage handoff differs from preflight selection")
	}
	v := p.v
	receipt := handoff.Receipt()
	source, err := v.Verify(v.Identity())
	if err != nil {
		return nil, HPSBootObservation{}, err
	}
	held, generation := v.coldSource(source), receipt.Shared || receipt.Generation == source.Bridges.Generation
	if rearm && menu != nil {
		closed := menu.returned.After
		if receipt.Shared {
			generation = receipt.Generation > 0 && closed.Generation == source.Bridges.Generation
			held = menu.self == menu && menu.verifier == v && v.menuSession == menu && menu.closed && menu.closeErr == nil &&
				(menu.storageResumed || menu.storage.SameStore(handoff)) && menu.nextAttempted && menu.returned.Frames > 0 &&
				menu.source.Digest == source.Digest && closed.Owner == source.Bridges.Owner && v.reconfigurationSource(source)
		} else {
			generation = closed.Generation <= ^uint64(0)-3 && receipt.Generation == source.Bridges.Generation &&
				receipt.Generation == closed.Generation+3
			held = menu.self == menu && menu.verifier == v && v.menuSession == menu && menu.closed && menu.closeErr == nil &&
				menu.storageResumed && menu.nextAttempted && menu.returned.Frames > 0 &&
				menu.source.Digest == source.Digest && closed.Owner == source.Bridges.Owner &&
				source.Bridges.Generation <= ^uint64(0)-3 && v.reconfigurationSource(source)
		}
	} else if rearm {
		v.computerMu.Lock()
		delta := v.computerReturnDelta
		if delta == 0 {
			delta = 2
		}
		returned := v.computerClosed && (delta == 2 || delta == 3) &&
			source.Bridges.Generation > delta && v.computerGeneration == source.Bridges.Generation-delta
		fromReturn := handoff.ReturnedFrom()
		if receipt.Shared {
			if v.prShellClosed && source.Bridges.Generation > 3 && v.prShellGeneration == source.Bridges.Generation-3 &&
				v.prShellReturn == source.Bridges {
				returned = true
			} else {
				returned = returned && v.computerReturn == source.Bridges
			}
			generation = receipt.Generation > 0
		} else if receipt.Generation == source.Bridges.Generation &&
			((v.computerClosed && v.computerSDResumed &&
				v.computerReturn.Generation > 0 && v.computerReturn.Generation < source.Bridges.Generation &&
				fromReturn == (sdcontrol.Receipt{Owner: v.computerReturn.Owner, Generation: v.computerReturn.Generation})) ||
				(v.prShellClosed && v.prShellSDResumed &&
					v.prShellReturn.Generation > 0 && v.prShellReturn.Generation < source.Bridges.Generation &&
					fromReturn == (sdcontrol.Receipt{Owner: v.prShellReturn.Owner, Generation: v.prShellReturn.Generation}))) {
			returned = true
			generation = true
		} else {
			generation = receipt.Generation < source.Bridges.Generation
		}
		v.computerMu.Unlock()
		held = v.reconfigurationSource(source) && returned
	}
	activeValid := !receipt.Active && !receipt.Prepared
	if handoff.Concurrent() {
		activeValid = receipt.Shared && receipt.Active && receipt.Prepared
	}
	if !held || !generation || !activeValid || receipt.Owner != source.Bridges.Owner {
		return nil, HPSBootObservation{}, errors.New("native fabric: retained storage or verified return differs from live ownership")
	}
	region, err := v.reserveStoredSource(p.payload, source, rearm, reserve)
	p.region = region // Retain even a reservation returned together with an error.
	if err != nil {
		return nil, HPSBootObservation{}, err
	}
	var validatedPayload []byte
	var validatedDigest *[32]byte
	if p.payloadValidated && len(p.payload) > 0 {
		validatedPayload = p.payload
		d := p.payloadDigest
		validatedDigest = &d
	}
	transfer, err := v.newSourceConfigurationTransfer(p.control, p.configuration, region, source, rearm, p.program, validatedPayload, validatedDigest)
	if err != nil {
		return nil, HPSBootObservation{}, err
	}
	transfer.binding.handoff = handoff
	transfer.binding.menuReturn = menu
	prepare := transfer.beforeStart
	transfer.beforeStart = func() error {
		var current *packagestore.Selection
		var err error
		if menu != nil {
			if err = menu.checkArena(); err != nil {
				return err
			}
			if handoff.Receipt().Shared {
				if !handoff.SameStore(menu.storage) {
					return errors.New("native fabric: storage handoff differs from menu store")
				}
				current, err = handoff.Selection()
			} else {
				current, err = handoff.SelectionAfterReturn(menu.storage, menu.returned.After.Owner, menu.returned.After.Generation)
			}
		} else {
			current, err = handoff.Selection()
		}
		if err != nil {
			return err
		}
		if current != selection || handoff.Receipt() != receipt {
			return errors.New("native fabric: retained storage handoff changed before configuration")
		}
		return prepare()
	}
	return transfer, source, nil
}
