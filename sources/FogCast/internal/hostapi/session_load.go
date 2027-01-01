package hostapi

import (
	"context"
	"log/slog"
	"time"

	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/internal/hidkeys"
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

// loadMedia types the keys that load the started title's tape or disk, if the
// launch asked for it. It works behind the launch's answer, and gives up when
// the session ends or the player types.
func (s *sessionCoordinator) loadMedia(ctx context.Context, gameID string) {
	planner, ok := s.service.(interface {
		LoadKeys(context.Context, string) (fogcast.LoadKeys, error)
	})
	input, attached := s.inputStatus()
	if asked, _ := ctx.Value(mediaLoadKey{}).(bool); !asked || !ok || !attached || input.SessionID == "" {
		return
	}
	started, typed := time.Now(), s.playerKeys.Load()
	go func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), mediaLoadLimit)
		defer cancel()
		plan, err := planner.LoadKeys(ctx, gameID)
		if err != nil {
			slog.Warn("load command is unknown", "game", gameID, "error", err)
			return
		}
		wait := time.Until(started.Add(plan.Boot))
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
			if _, err := s.tapCoreKey(ctx, input.SessionID, event, key.Modifiers); err != nil {
				slog.Warn("load command was not typed", "game", gameID, "error", err)
				return
			}
			wait = mediaLoadKeyGap
		}
	}()
}
