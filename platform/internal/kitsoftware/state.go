// Package kitsoftware owns durable userspace selection independently of the
// replaceable services. A repository must reside on verified persistent storage.
package kitsoftware

import (
	"errors"
	"fmt"
	"github.com/fes-system/fes/sources/software/appliance/software"
	"github.com/fes-system/fes/sources/software/appliance/softwarecontrol"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	ErrConflict = errors.New("software selection conflict")
	ErrBusy     = errors.New("software activation waiting for idle maintenance")
)

type Request = softwarecontrol.Request
type Operation = softwarecontrol.Operation
type Receipt = softwarecontrol.Receipt
type State = softwarecontrol.State

// Repository serializes short transactions separately from the single activation
// worker. Update commits and syncs the result before returning success.
type Repository interface {
	Read() (State, error)
	Update(func(*State) error) error
	WorkerLock() (func(), error)
}

func validOwner(s string) bool {
	return len(s) <= 160 && utf8.ValidString(s) && strings.TrimSpace(s) == s && s != "" && strings.IndexFunc(s, unicode.IsControl) < 0
}

func validateState(s State) error {
	if s.Version != 1 || !software.ValidID(s.Selected) || (s.Previous != "" && !software.ValidID(s.Previous)) || s.Receipts == nil {
		return errors.New("invalid software state")
	}
	if s.Pending != nil {
		p := s.Pending
		if !software.ValidID(p.ID) || !software.ValidID(p.Candidate) || !validOwner(p.Requester) || p.Generation != s.Generation || p.Previous != s.Selected {
			return errors.New("invalid software operation")
		}
		switch p.Phase {
		case "queued", "applying", "recovering", "blocked":
		default:
			return errors.New("invalid software phase")
		}
		if _, ok := s.Receipts[p.ID]; ok {
			return errors.New("pending software request already completed")
		}
	}
	if s.Unreleased != nil {
		receipt, ok := s.Receipts[s.Unreleased.ID]
		if !ok || receipt.Request != *s.Unreleased || receipt.Result == "cancelled" || s.Pending != nil {
			return errors.New("invalid software completion journal")
		}
	}
	for id, r := range s.Receipts {
		if id != r.ID || !software.ValidID(id) || !software.ValidID(r.Candidate) || !validOwner(r.Requester) || r.Generation > s.Generation {
			return errors.New("invalid software receipt")
		}
		switch r.Result {
		case "accepted", "recovered", "cancelled":
		default:
			return errors.New("invalid software receipt result")
		}
	}
	return nil
}

// retainedGenerations bounds the receipt ledger. Status reads the whole ledger
// on every request, and the host asks for it constantly.
const retainedGenerations = 64

// pruneReceipts keeps the receipts that replays of recent operations need:
// every receipt at the current generation (the only one Queue accepts), the
// unreleased completion's, and every receipt of the retainedGenerations newest
// older generations. Whole generations are kept, so the receipt of the
// operation that ended a generation stays with any cancellations beside it.
// A replay of a pruned operation carries its past generation and is refused as
// a conflict. The ID itself is forgotten: a hand-made request that reuses it
// with the current generation is new work.
func pruneReceipts(s *State) {
	var older []uint64
	for _, r := range s.Receipts {
		if r.Generation < s.Generation {
			older = append(older, r.Generation)
		}
	}
	slices.Sort(older)
	older = slices.Compact(older)
	if len(older) <= retainedGenerations {
		return
	}
	floor := older[len(older)-retainedGenerations]
	for id, r := range s.Receipts {
		if r.Generation < floor && (s.Unreleased == nil || id != s.Unreleased.ID) {
			delete(s.Receipts, id)
		}
	}
}

// Queue is idempotent by the complete request, including its original expected
// generation. An identifier with a retained receipt is never reused.
func Queue(r Repository, req Request) error {
	if !software.ValidID(req.ID) || !software.ValidID(req.Candidate) || !validOwner(req.Requester) {
		return errors.New("invalid software activation request")
	}
	return r.Update(func(s *State) error {
		if old, ok := s.Receipts[req.ID]; ok {
			if old.Request == req {
				return nil
			}
			return ErrConflict
		}
		if s.Unreleased != nil {
			return ErrConflict
		}
		if s.Pending != nil {
			if s.Pending.Request == req {
				return nil
			}
			return ErrConflict
		}
		if req.Generation != s.Generation {
			return ErrConflict
		}
		s.Pending = &Operation{Request: req, Previous: s.Selected, Phase: "queued", Reason: "waiting for idle maintenance"}
		return nil
	})
}

func Cancel(r Repository, id string, generation uint64) error {
	return r.Update(func(s *State) error {
		if old, ok := s.Receipts[id]; ok && old.Result == "cancelled" && old.Generation == generation {
			return nil
		}
		p := s.Pending
		if p == nil || p.ID != id || p.Generation != generation || p.Phase != "queued" {
			return ErrConflict
		}
		s.Receipts[id] = Receipt{Request: p.Request, Result: "cancelled"}
		s.Pending = nil
		return nil
	})
}

func transition(r Repository, op Operation, from, to, reason string) error {
	return r.Update(func(s *State) error {
		p := s.Pending
		if p == nil || p.Request != op.Request || p.Previous != op.Previous || s.Generation != op.Generation || p.Phase != from {
			return ErrConflict
		}
		p.Phase, p.Reason = to, reason
		return nil
	})
}

// complete records completion only after the candidate or recovery release is
// running. Recovery may run this image's factory in place of an incompatible
// selection; that runtime fallback does not change the durable selection.
func complete(r Repository, op Operation, phase, result, reason string) error {
	return r.Update(func(s *State) error {
		p := s.Pending
		if p == nil || p.Request != op.Request || p.Previous != op.Previous || p.Phase != phase || s.Generation != op.Generation {
			return ErrConflict
		}
		if result == "accepted" {
			if s.Generation == ^uint64(0) {
				return fmt.Errorf("selection generation exhausted")
			}
			s.Previous, s.Selected = op.Previous, op.Candidate
			s.Generation++
		}
		s.Unreleased = &op.Request
		s.Receipts[op.ID] = Receipt{Request: op.Request, Result: result, Reason: reason}
		s.Pending = nil
		return nil
	})
}

// cancelBlocked records operator recovery after the caller proves a compatible
// release is running. It leaves the durable selection unchanged and keeps the
// exact maintenance request unreleased for the supervisor's next tick.
func cancelBlocked(r Repository, id string, generation uint64, reason string) error {
	return r.Update(func(s *State) error {
		p := s.Pending
		if p == nil || p.ID != id || p.Generation != generation || p.Phase != "blocked" || s.Generation != generation || s.Unreleased != nil {
			return ErrConflict
		}
		s.Receipts[p.ID] = Receipt{Request: p.Request, Result: "recovered", Reason: reason}
		s.Pending = nil
		s.Unreleased = &p.Request
		return nil
	})
}
