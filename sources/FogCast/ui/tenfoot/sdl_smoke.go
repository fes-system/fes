//go:build sdl3

package tenfoot

/*
#cgo pkg-config: sdl3
#include "sdl_cgo.h"
*/
import "C"

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/rooms"
)

// runSmoke drives Home: it waits for the host library, moves the focus by
// keyboard, mouse and a virtual gamepad, then launches a playable title.
func runSmoke(ctx context.Context, opts Options, app *App, dev gfx.Device, pads *sdlPadSet, textures, labels map[string]gpuTexture, renderer *C.SDL_Renderer) error {
	evidence := map[string]any{
		"api": opts.APIBase,
	}
	step := func() Snapshot {
		pumpSDL(app, pads, time.Now(), renderer)
		app.Tick(time.Now())
		snap := app.Snapshot()
		_ = presentFrame(dev, snap, textures, labels, snap.GPUParked)
		return snap
	}

	for {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("smoke: Home did not read the library: %w (%s)", err, app.Snapshot().Status)
		}
		pollGamepads(app, pads, map[Command]bool{}, nil, time.Now())
		snap := step()
		if snap.Room.Open && snap.Room.Err != "" {
			return fmt.Errorf("smoke: room %s: %s", snap.Room.ID, snap.Room.Err)
		}
		if snap.Room.Open && !snap.Room.Starting && snap.Room.CachedGames >= 2 && snap.Room.Destination.Set() {
			evidence["room"] = snap.Room.ID
			evidence["games"] = snap.Room.CachedGames
			break
		}
		C.SDL_Delay(10)
	}

	if err := smokeKeyboardNav(app, pads, evidence); err != nil {
		return err
	}
	if err := smokeMouse(app, pads, evidence); err != nil {
		return err
	}

	id := C.fogcast_attach_virtual_gamepad()
	if id != 0 {
		defer C.SDL_DetachVirtualJoystick(id)
		padReady := time.Now().Add(2 * time.Second)
		if deadline, ok := ctx.Deadline(); ok && deadline.Before(padReady) {
			padReady = deadline
		}
		for time.Now().Before(padReady) {
			if err := ctx.Err(); err != nil {
				break
			}
			pumpSDL(app, pads, time.Now(), renderer)
			if pads.handle(id) != nil {
				break
			}
			C.SDL_Delay(5)
		}
		if pads.handle(id) == nil {
			if pad := C.SDL_OpenGamepad(id); pad != nil {
				pads.attach(app, id, pad, false)
			}
		}
	}
	evidence["gamepads"] = pads.len()
	evidence["gamepad"] = pads.handle(id) != nil
	if pads.handle(id) != nil {
		// The mouse may have left focus on the last title: try both ways.
		before := smokeFocus(app)
		for _, button := range []C.int{C.SDL_GAMEPAD_BUTTON_DPAD_RIGHT, C.SDL_GAMEPAD_BUTTON_DPAD_LEFT} {
			if err := virtualPress(app, pads, id, button); err != nil {
				break
			}
			for i := 0; i < 50 && ctx.Err() == nil && smokeFocus(app) == before; i++ {
				step()
				C.SDL_Delay(5)
			}
			if smokeFocus(app) != before {
				evidence["gamepad_nav"] = true
				break
			}
		}
	}

	// Walk the shelf to a title Confirm launches. Home looks up a title's
	// releases after focus lands, so give each title time to resolve.
	settled := func() (hostclient.Game, bool) {
		for wait := 0; wait < 200 && ctx.Err() == nil; wait++ {
			if app.Snapshot().Room.Destination.Availability != rooms.AvailChecking {
				break
			}
			step()
			C.SDL_Delay(10)
		}
		return smokeLaunchable(app)
	}
	game, ok := settled()
	for i := 0; !ok && i < 24; i++ {
		if err := ctx.Err(); err != nil {
			break
		}
		if err := virtualKey(app, pads, C.SDLK_RIGHT); err != nil {
			return err
		}
		step()
		game, ok = settled()
	}
	if !ok {
		return fmt.Errorf("smoke: no unblocked title on Home for POST /api/v1/session/launch (%s)", padDump(app, pads))
	}
	evidence["launch_focus"] = game.ID

	if err := virtualKey(app, pads, C.SDLK_RETURN); err != nil {
		return err
	}
	evidence["keyboard_launch"] = true
	for {
		snap := app.Snapshot()
		launch := snap.Launch
		if launch.HTTPStatus != 0 || launch.Phase == "ok" || launch.Phase == "host" || launch.Phase == "error" {
			break
		}
		if snap.Room.Choice.Open {
			// Several editions: take the first, as a person would.
			if err := virtualKey(app, pads, C.SDLK_RETURN); err != nil {
				return err
			}
		}
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("smoke: host launch did not POST /api/v1/session/launch: %#v: %w", launch, err)
		}
		step()
		C.SDL_Delay(10)
	}
	launch := app.Snapshot().Launch
	httpStatus := launch.HTTPStatus
	if httpStatus == 0 && (launch.Phase == "launching" || launch.Phase == "idle") {
		return fmt.Errorf("smoke: host launch did not POST /api/v1/session/launch: %#v", launch)
	}
	if httpStatus == 0 {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("smoke: host launch did not POST /api/v1/session/launch: %#v: %w", launch, err)
		}
		if reason := launchBlockReason(game); reason != "" {
			return fmt.Errorf("smoke: focused title is blocked (%s); refusing POST /api/v1/session/launch fallback: %#v", reason, launch)
		}
		result, err := app.client.Launch(ctx, game.ID)
		if err != nil {
			return fmt.Errorf("smoke: POST /api/v1/session/launch: %w", err)
		}
		if result.HTTPStatus == 0 {
			return fmt.Errorf("smoke: POST /api/v1/session/launch returned no HTTP status")
		}
		httpStatus = result.HTTPStatus
		evidence["launch_ui"] = launch.Message
		evidence["launch_phase"] = "host"
		evidence["launch_error"] = result.ErrorCode
		evidence["launch_message"] = result.ErrorMessage
		evidence["launch_game_id"] = game.ID
	} else {
		evidence["launch_phase"] = launch.Phase
		evidence["launch_error"] = launch.ErrorCode
		evidence["launch_message"] = launch.Message
		evidence["launch_game_id"] = launch.GameID
	}
	evidence["launch_status"] = httpStatus
	if httpStatus == 0 {
		return fmt.Errorf("smoke: host launch HTTP status missing: %#v", evidence)
	}

	payload, err := json.Marshal(evidence)
	if err != nil {
		return err
	}
	fmt.Printf("tenfoot-smoke %s\n", payload)
	return nil
}

// smokeFocus names what Home's focus points at.
func smokeFocus(app *App) string {
	d := app.Snapshot().Room.Destination
	return string(d.Kind) + "|" + d.GameID + "|" + d.Label
}

// smokeLaunchable is the focused title when Confirm launches it.
func smokeLaunchable(app *App) (hostclient.Game, bool) {
	d := app.Snapshot().Room.Destination
	switch d.Confirm() {
	case rooms.ConfirmLaunch, rooms.ConfirmChoose:
	default:
		return hostclient.Game{}, false
	}
	if game, ok := d.Game(); ok {
		return game, true
	}
	for _, game := range d.Matches {
		if game.LaunchEligible() {
			return game, true
		}
	}
	return hostclient.Game{}, false
}

func smokeKeyboardNav(app *App, pads *sdlPadSet, evidence map[string]any) error {
	before := smokeFocus(app)
	evidence["keyboard_focus_before"] = before
	if err := virtualKey(app, pads, C.SDLK_RIGHT); err != nil {
		return err
	}
	after := smokeFocus(app)
	if after == before {
		if err := virtualKey(app, pads, C.SDLK_DOWN); err != nil {
			return err
		}
		after = smokeFocus(app)
	}
	evidence["keyboard_focus_after"] = after
	if after == before {
		return fmt.Errorf("smoke: keyboard navigation did not move Home's focus (%s)", padDump(app, pads))
	}
	if err := virtualKey(app, pads, C.SDLK_LEFT); err != nil {
		return err
	}

	// Details opens over Home and Esc closes it.
	if err := virtualKey(app, pads, C.SDLK_SLASH); err != nil {
		return err
	}
	if app.Snapshot().Detail.Open {
		evidence["keyboard_details"] = true
		if err := virtualKey(app, pads, C.SDLK_ESCAPE); err != nil {
			return err
		}
		if app.Snapshot().Detail.Open {
			return fmt.Errorf("smoke: Esc did not close Details")
		}
	}
	if !app.Snapshot().Room.Open {
		return fmt.Errorf("smoke: keyboard left Home (%s)", padDump(app, pads))
	}
	evidence["keyboard_nav"] = true
	evidence["affinity_after_keyboard"] = app.Affinity().Kind.String()
	return nil
}

// smokeMouse moves the mouse over Home: the hints follow the mouse.
func smokeMouse(app *App, pads *sdlPadSet, evidence map[string]any) error {
	screen := app.Snapshot().Screen
	if err := virtualMouseMove(app, pads, screen.Width/2, screen.Height/2); err != nil {
		return err
	}
	kind := app.Affinity().Kind
	evidence["affinity_after_mouse"] = kind.String()
	if kind != InputMouse {
		return fmt.Errorf("smoke: mouse movement did not take input affinity (%s)", padDump(app, pads))
	}
	evidence["mouse_nav"] = true
	return nil
}

func virtualMouseMove(app *App, pads *sdlPadSet, x, y int) error {
	now := time.Now()
	ev := C.FogcastEvent{kind: evMouseMove, x: C.int(x), y: C.int(y)}
	if handleSDLEvent(app, pads, &ev, now, nil) {
		return nil
	}
	app.Tick(now)
	return nil
}

func virtualKey(app *App, pads *sdlPadSet, key C.int) error {
	now := time.Now()
	down := C.FogcastEvent{kind: evKey, code: key, down: 1}
	if handleSDLEvent(app, pads, &down, now, nil) {
		return nil
	}
	app.Tick(now)
	up := C.FogcastEvent{kind: evKey, code: key, down: 0}
	_ = handleSDLEvent(app, pads, &up, now, nil)
	app.Tick(now)
	return nil
}

func virtualPress(app *App, pads *sdlPadSet, id C.SDL_JoystickID, button C.int) error {
	held := map[Command]bool{}
	pad := pads.handle(id)
	if pad == nil {
		return fmt.Errorf("smoke: virtual gamepad %d is not open (%s)", int(id), padDump(app, pads))
	}
	set := C.fogcast_virtual_button_on(pad, button, 1)
	if set == 0 {
		return fmt.Errorf("smoke: virtual button down: %s", sdlError())
	}
	C.SDL_PumpEvents()
	now := time.Now()
	pumpSDL(app, pads, now, nil)
	if pollGamepads(app, pads, held, nil, now) {
		return nil
	}
	if len(held) == 0 {
		cmd := commandFromSDLButton(button)
		if cmd != CmdNone && cmd != CmdQuit {
			return fmt.Errorf("smoke: SDL gamepad path did not apply %v (%s)", cmd, padDump(app, pads))
		}
	}
	app.Tick(now)
	if C.fogcast_virtual_button_on(pad, button, 0) == 0 {
		return fmt.Errorf("smoke: virtual button up: %s", sdlError())
	}
	C.SDL_PumpEvents()
	now = time.Now()
	pumpSDL(app, pads, now, nil)
	pollGamepads(app, pads, held, nil, now)
	app.Tick(now)
	return nil
}
