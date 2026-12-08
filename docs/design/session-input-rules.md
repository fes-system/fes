# Who may drive a running session's input

Status: rule map for review ([#55](https://github.com/fes-system/fes/issues/55)).
This page records today's behaviour and lists the decisions it leaves open.
It changes no code. The input fence stays as it is until those decisions are
made.

The map was read from `main` at `e5f75ecad`. Paths are relative to
`sources/FogCast/`. A cell marked **unverified** could not be settled from the
code alone and needs a kit run.

## Corrections to the hardware notes in #55

- **The paired path does not go through `kitLeaseFromConnection`.** When
  paired, `fetchHealth` replaces the lease with the raw agent lease from
  `GET /api/v1/launcher/kit-lease` and blanks `Connection`
  (`ui/tenfoot/app_poll_health.go:62-68`). A `held` / `fogcast@powerboat`
  lease is then not foreign (`kitlease/contract.go:85-89`).
  `kitLeaseFromConnection` (`ui/tenfoot/app_poll_state.go:232-241`) runs on the
  **unpaired** path. There its busy→held mapping would allow a `fogcast@`
  owner by itself. Only the raw-connection clause in `playHIDFailClosedLocked`
  refuses.
- **"pad recovery denied by kit lease" is never logged on `main`.** It is
  returned as an error (`ui/tenfoot/sdl_keyboard_unavailable_recovery.go:52`),
  and both callers drop it and retry every 250 ms. Where the line seen on
  Kit B came from is **unverified**; the temporary logging build is the likely
  source.
- **The 503 `INPUT_UNCONFIRMED` was not a lease refusal.** A lease refusal is
  403 `KIT_LEASE_DENIED`. `INPUT_UNCONFIRMED` means delivery was not
  confirmed: the bridge receipt or PONG was missing or did not match
  (`host/remote_input_transport.go:317-332`), the frame write failed, or the
  sink confirmation failed (`host/remote_input_events.go:40-44`, `:145-146`,
  `:313-314`). The host that
  answered had already passed its own lease check. The cause is
  **unverified**.

## Rule sites

| # | Site | Rule | Refusal | Pinned by |
|---|---|---|---|---|
| 1 | `ui/tenfoot/app_play_input.go:295-318` `playHIDFailClosedLocked` | 1. Unpaired and `ForeignHID(health.Connection)` → closed. 2. Paired with no lease observation → closed. 3. Unpaired with no lease observation → **open**. 4. `KIT_LEASE_DENIED`/`KIT_LEASE_BUSY` → closed. 5. Else `ForeignHID(kitLease)`. | Boolean; callers drop input silently | `input_test.go` `TestKitHostForeignSessionPadChordDoesNotStop`; `native_keyboard_pad_app_linux_test.go` `TestPadOnlyAuthorityRejectsForeignAndDeniedLease`. (`TestKitHostMenuChordDoesNotQuitForeignSession` does not reach this rule: it drives `applyPressed`, whose kit-host Start suppression is unconditional, `input.go:481-491`.) |
| 2 | `ui/tenfoot/session_pad.go:67` `sessionPadLocked` | Fail-closed, stopping or retry-stop → consume the event, suppress held pads, no forward (`:88-99`). Chord Stop on a kit host only when `kitHostOwnsActiveSessionLocked` (`:179-207`). `localcore.go:186-188` already swallows pads while `hostAwaitStatus \|\| kitHostPreparing`. | Silent drop; Select+Start does not stop | `input_test.go` `TestKitHostOwnedSessionPadChordStops` |
| 3 | `ui/tenfoot/sdl_keyboard_unavailable_recovery.go:47` `padOnlyAuthorityLocked` | Rule 1, then unpaired kit host with fresh, ready, generation-matched health and session (`:54-56`) | Error dropped; the V2 `recover` handshake is never sent | `native_keyboard_pad_app_linux_test.go` |
| 4 | `ui/tenfoot/room_destination.go:163-172` `foreignKitLeaseLocked` | Paired: `ForeignHID(kitLease)`. Unpaired: literal `Connection.State == "busy"`. Launch and browse only. | "In use. Someone else is playing on this machine…" (`localcore.go:21`) | `room_destination_test.go` `TestForeignLeaseShowsInUseAndDoesNotLaunch` |
| 5 | `kitlease/contract.go:81-96` `ForeignHID` | `busy\|blocked\|recovery-required\|maintenance` → foreign. `held\|revoking` → foreign unless the owner is empty or starts with `fogcast@`. Else not foreign. | — | `kitlease/contract_test.go` `TestForeignHIDFailClosed` |
| 5b | `kitlease/contract.go:102-115` `HostlessAllows` | `kit-hostless` held for `offline-cache-hit-launch` may only stop and attach, detach or stream input | Agent 403 `KIT_LEASE_DENIED` (`internal/httpapi/kit_lease.go:147-165`) | `kitlease/contract_test.go` `TestHostlessAndForeignSession` (allowlist, `:84-85`). `internal/kitlease/hostless_test.go` only checks the kit-local-core purpose. |
| 6 | `fogcast/discovery_mesh.go:124-153` `connectionFromStatus` | `held` and not owned by this host process → `busy` + owner. `maintenance` → `busy`. `blocked\|revoking\|recovery-required` → `recovery-required`. | — | `fogcast/discovery_test.go`. (`ui/tenfoot/client_test.go` `TestKitLeaseConnectionMapsGuardStates` pins `kitLeaseFromConnection`, not this mapping.) |
| 7 | `internal/hostapi/session_media_input.go` | `sendCoreKey`: `playHIDForeign` reads the **global foreground** target and fails **open** without a provider (`:308-317`). `tapCoreKey`: target-scoped, fails **closed**, needs `ready`/`active` (`:283-306`). | 403 `KIT_LEASE_DENIED` | `internal/hostapi/server_test.go` `TestSessionPlayHIDReachesAttachedInputAndFailClosedOnForeignLease`; `remote_stream_test.go` `TestSessionInputTapRejectsForeignLeaseAndInvalidKey` |
| 8 | `internal/hostapi/launcher.go` | Paired `POST /api/v1/launcher/input` has **no** `ForeignHID` check. It needs the host's live stream and an exact session (`launcher_input.go:16-46`). Paired clients cannot reach `/api/v1/session/input/{event,tap,…}`. | 503 `INPUT_UNAVAILABLE`, 409 `INPUT_BUSY`, 404 | `launcher_tenfoot_policy_test.go` |
| 9 | mister-agent `internal/input/local.go` | Raw pad and mouse frames on the local socket are **lease-blind** (`:78-79`). In recovery mode (managed bundles or `FOGCAST_LOCAL_KEYBOARD_V2=1`), all raw frames drop until a V2 `recover` (`:358-361`). Recovery mode also latches the V2 guard (`:130-132`), so raw keyboard frames stay dropped even after `recover` (`:362-365`, `local_v2.go:400-405`). Delegated keyboard frames need the lease generation plus the host's own generation or a holder's `local-keyboard` grant. | Drop counter only. The recovery-mode and V2-guard drops `continue` past the only `warnLocalDrops()` call (`:404`), so the log line `kit-local input frames dropped` (≤1/s) appears only after a later frame gets past those checks. A connection that never sends `recover` drops every frame with no log line. | `internal/input/local_*_test.go` |
| 10 | `ui/tenfoot/local_keyboard_delegation.go:40-67` (not in the issue list) | An HID-keyboard core under a foreign `busy` lease is explicitly **admitted** when the lease owner matches (`:56-57`). The native V2 keyboard binding has no foreign check (`native_keyboard_app_boundary_linux.go:44-63`). | — | `local_keyboard_delegation_test.go` |

Owner strings: a host claims as `fogcast@<hostname>`
(`fogcast/service_lifecycle.go:89-90`). A kit-host embedded host claims as
`fogcast@kit` (`targetclient/kit_lease.go:93-104`).

## Today's outcomes

Columns give who launched the session. "Paired host" is the host this kit's
paired UI is paired to.

| Input ↓ / launched by → | This kit's Home screen | The paired host | Another (unpaired) host |
|---|---|---|---|
| **Local pad, paired kit UI** | Allowed (owner `fogcast@<paired>`, raw `held`). Caveat: an agent in recovery mode drops raw frames, and paired Tenfoot never sends V2 `recover`. Which kits run that combination is **unverified**. | Allowed (same caveat) | Allowed: any `fogcast@` owner passes `ForeignHID`. Whether the paired host's session view shows the other host's session as `active` is **unverified**. A non-`fogcast@` owner is refused silently. |
| **Local pad, unpaired kit-host UI** (Kit B) | Allowed: the embedded host owns the lease, so the connection is `active` | **Refused, silent.** The connection reads `busy` (`app_play_input.go:296-301` → `session_pad.go:88-99`) and pad recovery is never re-armed. | **Refused, silent** (same lines). This is the Kit B case. |
| **Launching host's remote input** | Allowed by the lease rule | Allowed | Allowed by the lease rule. The Kit B 503 was a delivery failure. |
| **Another host's remote input** | 403 `KIT_LEASE_DENIED` at the host, then 403 `KIT_LEASE_REQUIRED` at the agent | Same | Same |
| **Local keyboard** | Allowed. An SDL-window kit host always blocks guest keyboard input. | Paired UI: allowed. Unpaired kit host: an HID keyboard is **admitted** by Tenfoot and then needs the holder's grant (**unverified**); a non-HID keyboard is refused silently, except that Backspace can still request Stop (inconsistency 3). | Same as the paired-host column |

## Inconsistencies

1. **Paired and unpaired UIs disagree about the same lease.** A
   `fogcast@powerboat` session is refused on an unpaired kit-host UI and
   allowed on a paired UI.
2. **`fogcast@` cannot tell hosts apart.** On the paired path, a session by
   any FogCast host, including one this kit is not paired to, is not foreign.
3. **On a kit host, pad and keyboard differ under a foreign lease.** The pad
   is dropped, an HID keyboard is admitted, and the native V2 keyboard has no
   foreign check. Stop also differs: the pad chord and F12, Guide and
   Ctrl+Home need `kitHostOwnsActiveSessionLocked` (`session_pad.go:186`,
   `hardware_room.go:423-427`). On the SDL and legacy evdev keyboard paths,
   Backspace does not. It reaches `startStopLocked` through `ConsumePlayHID`
   and `ChromeStop` (`app_play_input.go:172-183`, `:259-266`) or through
   `CommandFromKey`, then `app_commands.go:220-223`, with no ownership check.
   The managed native V2 path passes it on only while its mapped pad is
   active and swallows it otherwise
   (`native_keyboard_ui_dispatch_linux.go:69-82`). Whether that Stop request
   takes effect on a foreign session is **unverified**.
4. **The "In use" copy and the input fence use different rules on unpaired.**
   The copy uses literal `busy`. The fence uses `ForeignHID`, which also covers
   `blocked\|recovery-required\|maintenance`. `connectionFromStatus` never
   emits `blocked` and maps `maintenance` to `busy`
   (`fogcast/discovery_mesh.go:136-146`), so in practice only
   `recovery-required` differs: it blocks input without saying "In use".
5. **`connectionFromStatus` folds states.** An owned lease in `revoking` reads
   as `recovery-required`, so the host's own UI fences it.
6. **Host play and tap checks differ.** Play fails open without a provider and
   reads the foreground target. Tap fails closed and reads the scoped target.
7. **Paired `/api/v1/launcher/input` has no lease check.** It relies on the
   host holding a live stream.
8. **The agent's raw local socket is lease-blind.** For pad and mouse, Tenfoot
   is the only ownership gate, except that recovery mode drops everything
   until an unpaired kit host sends `recover`.
9. **An unpaired client with no lease observation is open.** Paired fails
   closed in the same case.
10. **Tests pin states the producers never emit.**
    `TestPairedKitLeaseIgnoresSelectedTargetBusyAndBlocksOwnForeignLease`
    feeds a paired lease `busy`, which the agent never reports. The
    `"foreign health"` case in `TestPadOnlyAuthorityRejectsForeignAndDeniedLease`
    uses connection `held`, which `connectionFromStatus` never emits. Nothing
    pins a paired kit with a `fogcast@<other host>` lease and a local pad.

## What the user sees when refused

- **Kit pad or keyboard during play:** nothing. Presses are swallowed and
  Select+Start does nothing. The exception is Backspace on an SDL or legacy
  evdev keyboard, which can still request Stop (inconsistency 3). Select is
  dropped before it can open the hardware room, so the user may have no way
  to reach the lease line. That is **unverified**.
- **Launch or browse while foreign:** "In use. Someone else is playing on this
  machine. You can play when they're done." When paired lease status is
  unknown: "Can't tell if this machine is free."
- **Host API:** 403 `KIT_LEASE_DENIED` "kit lease is foreign; HID is
  fail-closed". 503 `INPUT_UNCONFIRMED`, 503 `INPUT_UNAVAILABLE`, 409
  `INPUT_BUSY`.
- **Agent:** 403 `KIT_LEASE_REQUIRED`. Log line
  `kit-local input frames dropped total=N`, but not for recovery-mode or
  V2-guard drops on a connection that never sends `recover` (rule site 9).

## Decisions for Deano

These are open. This page does not answer them.

1. **The kit's own pad under another host's session.** Should an unpaired kit
   UI's pad drive a session another host launched (the Kit B case)? Today it
   does not, while a paired UI's pad does.
2. **Which owners count as "ours".** Should a paired UI accept any `fogcast@`
   owner, or only the host it is paired to? The latter needs the paired host's
   owner string in the paired lease response.
3. **Telling the user.** When the kit refuses its own pad, should it say why,
   for example a toast "Controlled by powerboat" plus a way to stop or take
   over? Today it is silent, and Select+Start does nothing.
4. **Pad and keyboard parity.** Should the pad and the HID keyboard follow one
   rule under a foreign lease? Today they differ.
5. **Fail-open cases.** Should host play-input and unpaired Tenfoot fail
   closed when lease state is unknown, as tap and paired already do?
6. **Tests.** Once 1–5 are settled, rewrite the tests that pin unreachable
   states (inconsistency 10) to the decided matrix.
