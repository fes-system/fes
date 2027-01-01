package hostapi

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/internal/hidkeys"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/remoteinput"
)

const (
	// mediaLoadLimit ends a load that has not finished typing.
	mediaLoadLimit = time.Minute
	// mediaLoadKeyGap lets a ROM see one key released before the next. A
	// Spectrum needs it between two equal keys.
	mediaLoadKeyGap = 150 * time.Millisecond
)

type mediaLoadKey struct{}

// withMediaLoad asks a launch to type the computer's own load command once it
// has started. Only the menu asks; a tool that launches a title types its own.
func withMediaLoad(ctx context.Context) context.Context {
	return context.WithValue(ctx, mediaLoadKey{}, true)
}

// loadTyping is the load a session has under way.
type loadTyping struct {
	mu     sync.Mutex // held while a load types
	cancel context.CancelFunc
	// typist holds the load's own input bridge on a host with no remote input,
	// as on the kit itself. It is attached only while it types.
	typist *sessionCoordinator
}

// loadTypist returns the coordinator whose input bridge types a load: this
// one, or one with a bridge of its own. It is nil if this host has neither.
func (s *sessionCoordinator) loadTypist() (*sessionCoordinator, error) {
	if s.remoteInput != nil {
		return s, nil
	}
	if s.load.typist != nil {
		return s.load.typist, nil
	}
	root := s
	if s.root != nil {
		root = s.root
	}
	if root.loadInputFactory == nil {
		return nil, s.missingRemoteInput()
	}
	input, err := root.loadInputFactory(s.target)
	if err != nil {
		return nil, err
	}
	s.load.typist = newSessionCoordinator(s.service, input, nil)
	s.load.typist.target = s.target
	return s.load.typist, nil
}

// loadMedia types the keys that load the started title's tape or disk, if the
// launch asked for it. It works behind the launch's answer, and gives up when
// the session ends or the player types.
func (s *sessionCoordinator) loadMedia(ctx context.Context, gameID string, launched protocol.Status) {
	planner, ok := s.service.(interface {
		LoadKeys(context.Context, string) (fogcast.LoadKeys, error)
	})
	if asked, _ := ctx.Value(mediaLoadKey{}).(bool); !asked || !ok {
		return
	}
	// Both name this launch, so its keys can't reach a game started after it.
	play := inputBindingForStatus(launched)
	input, _ := s.inputStatus()
	started, typed := time.Now(), s.playerKeys.Load()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), mediaLoadLimit)
	s.mu.Lock()
	previous := s.load.cancel
	s.load.cancel = cancel
	s.mu.Unlock()
	if previous != nil {
		previous()
	}
	go func() {
		defer cancel()
		s.load.mu.Lock()
		defer s.load.mu.Unlock()
		plan, err := planner.LoadKeys(ctx, gameID)
		if err != nil {
			slog.Warn("load command is unknown", "game", gameID, "error", err)
			return
		}
		if len(plan.Keys) == 0 {
			return
		}
		typist, err := s.loadTypist()
		if err != nil {
			slog.Warn("load command was not typed", "game", gameID, "error", err)
			return
		}
		wait := time.Until(started.Add(plan.Boot))
		if typist != s {
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
			status, err := s.service.Status(ctx)
			if err != nil || inputBindingForStatus(status) != play {
				return // The game ended before its computer was ready.
			}
			if err := typist.attachInputForStatus(ctx, status); err != nil {
				slog.Warn("load command was not typed", "game", gameID, "error", err)
				return
			}
			defer func() {
				if err := typist.detachInputBounded("load_typed"); err != nil {
					slog.Warn("load keyboard was not detached", "game", gameID, "error", err)
				}
			}()
			input, _ = typist.inputStatus()
			wait = 0
		}
		for _, key := range plan.Keys {
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait + key.Pause):
			}
			code, ok := hidkeys.Code(key.Usage)
			if !ok || s.playerKeys.Load() != typed {
				return
			}
			event := remoteinput.Event{Device: remoteinput.DeviceKeyboard, Kind: remoteinput.KindKey, Action: remoteinput.ActionPress, Code: code}
			if _, err := typist.tapCoreKey(ctx, input.SessionID, event, key.Modifiers); err != nil {
				slog.Warn("load command was not typed", "game", gameID, "error", err)
				return
			}
			wait = mediaLoadKeyGap
		}
	}()
}
