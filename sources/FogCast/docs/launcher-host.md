# Paired kit launcher connection

The host process can serve a second, authenticated HTTP listener for a kit
launcher. The primary host API remains bound to loopback and retains its Host
header restriction. Both listeners share the same library services, session
coordinator, and target/input lease owner.

Pass `--launcher-config /absolute/private/launcher-host.json` to `fogcast-api`.
On a machine with no local sofa UI, also pass `--headless` so FPGA launches do
not start the optional V4L2/FFmpeg session preview. Catalog, attract, and
session routes stay on this listener; kit tenfoot reconnects with the
existing `launcher.json` API URL for those. Kit-local play input does not use
this listener.

The file is a regular file readable only by its owner. Either form is valid.
One paired kit:

```json
{
  "listen": "0.0.0.0:8789",
  "token": "a-separately-generated-random-secret-of-at-least-32-characters",
  "target_id": "73dc9f5f-1a12-4a95-a820-a9b4e600769a"
}
```

Several paired kits. A target id appears once and a token appears once: a
bearer identifies exactly one kit, because stop, status, and input are
scoped to the kit that owns the session. Startup refuses one token paired
with more than one `target_id` and names the fix: mint a separate per-kit
bearer. The single-kit fields above may also be combined with `pairings`;
those two fields then count as one pairing, ahead of the list, and their
token may not be reused by a pairing.

```json
{
  "listen": "0.0.0.0:8789",
  "pairings": [
    {
      "token": "placeholder-token-for-kit-a-at-least-32-characters",
      "target_id": "73dc9f5f-1a12-4a95-a820-a9b4e600769a"
    },
    {
      "token": "placeholder-token-for-kit-b-at-least-32-characters",
      "target_id": "67c5f4e2-d288-49bb-9049-39ecf39cf6f6"
    }
  ]
}
```

The listen address uses a literal IP and explicit port. Every launcher token
is distinct from the host-to-agent token of every target in `config.toml`,
enabled or not; startup refuses a reuse. Tokens are compared in constant time
and are not written to public settings or logs.
Configuration is opt-in, read at host startup, and enables remote input
composition so successful FPGA launches attach the existing input bridge.
Generated media provisioning supplies the corresponding API URL, token, and
identity to the kit; the launcher does not obtain a kit lease credential.

Each request sends `Authorization: Bearer <token>` and
`X-FogCast-Target-ID: <target_id>`. The bearer must match a configured pairing
token. For everything except the two mesh content GETs, that target id must be
the matched token's kit. Catalogue, platform, health, attract, cache, combined library,
and presentation reads are served to every enabled paired kit, whether or not
it is the host's selected target. `GET /api/v1/session` returns the foreground
session only to the session owner; every other enabled paired kit receives its
own idle or active view and does not touch that session. `POST /api/v1/session/launch`
from a kit names that kit explicitly, so the kit menu launches on the kit
itself. Stop, launcher input, status, and session input are only for the
session owner. `GET /api/v1/mesh/content/source` and
`GET /api/v1/mesh/content/object` still accept any enabled configured kit, with
the launcher bearer, while another target stays selected. A disabled, unknown,
or unpaired target id is rejected. Missing or invalid authentication returns
401, identity mismatch returns 403, and unavailable routes return 404. Target
settings updates and admitted launcher operations are serialized so an
address/selection edit cannot redirect an in-flight launch.
Each paired kit has its own foreground session and input/media lifecycle.
`POST /api/v1/session/stop` is scoped to the paired kit; an optional `target`
in the stop body must name that same kit. Explicit host API launches replace
only the requested target. Unscoped Stop on the primary host API keeps its
active-then-selected behavior. Health, `rom_cached`, and `/api/v1/library/cache` stay target-scoped (#289).
On the public host API, `GET /api/v1/session?target=name`,
`GET /api/v1/status?target=name`, and target-bound
`POST /api/v1/session/launch` accept a configured target name. Stop accepts a
configured name in its `{"target":"name"}` body. An unconfigured explicit
name returns `404 TARGET_NOT_FOUND` (`target is not configured`). A configured
but unreachable target keeps the existing `503 TARGET_UNAVAILABLE` behavior
for session and status reads.
Host launch and Stop are unavailable until the configured host API reconnects.
For host titles the kit process never claims a target lease or calls a direct
target launch path; those lifecycle mutations go through the persistent host
session API.

Allowed operations are:

- `GET /api/v1/games`, `/api/v1/platforms`, `/api/v1/health`,
  `/api/v1/library/cache`. `GET /api/v1/status` is only for the session owner.
  Games may include `play_count` and `last_played_at` when user library state
  already has them (omitted when zero). When the selected target answers a
  lease-free cache inventory, games with remembered content also include
  `rom_cached` (`true` if that digest is in `/media/fat/fogcast/cache`,
  `false` if the target is up and the digest is absent). The field is omitted
  when the host cannot probe, and for ROM-less rows. It does not change launch
  admission. `GET /api/v1/library/cache` returns
  `{rom:{used_bytes,max_bytes,free_bytes,reachable}, synced_unix}` from that
  same inventory. Cover used/free stay on the kit `launcher-cache` store.
- `GET /api/v1/library/titles` is a paired library read, with the same
  bearer and `X-FogCast-Target-ID` admission as `GET /api/v1/games`. It is
  not a mesh content read. The body is the combined library projection.
  A missing bearer is 401 and a token for another kit is 403.
- `GET /api/v1/library/releases?game_key=` is a paired library read with
  the same admission as `GET /api/v1/games`. It lists one game's releases
  across systems for the `game_key` a `grouped=game` query returned.
- `GET /api/v1/library/hardware` includes `expansion_selection` when this
  listener's service accepts the single-entry next-start write.
- `POST /api/v1/library/core-entries` creates one library entry. The body
  keeps `title` and `package_id` (optional media fields stay on the same
  object). The listener forwards it unchanged after the bearer and
  paired-target checks, and pins the session target to the requesting kit.
  `PUT`, `PATCH` and `DELETE` on this collection stay unavailable, as do
  posts to a child path.
- `GET /api/v1/library/core-entries/{game_id}` reads one entry for ROM
  selection. The game ID is a strict slug.
- `GET /api/v1/library/core-entries/{game_id}/rom?rom_id={rom_id}` reads that entry's named
  ROM binding. The game ID is a strict slug. Extra suffixes stay unavailable.
- `PUT /api/v1/library/core-entries/{game_id}/rom` saves one named ROM
  selection. The body keeps `package_id`, `rom_id`, `expected_media_id` and
  `media_id`, and the listener forwards it unchanged after the bearer and
  paired-target checks. The game ID is a strict slug.
- `PUT /api/v1/library/core-entries/{game_id}/media-name` records the
  basename of an imported cassette after its media selection succeeds. The
  body keeps `expected_package_id`, `media_id` and `media_name`; the listener
  forwards it unchanged after bearer and paired-target checks. The host accepts
  the name only while that package and media remain selected. The game ID is a
  strict slug and extra suffixes are unavailable.
- `PUT /api/v1/library/core-entries/{game_id}/expansion` saves that one
  selection. The game ID is a strict slug. The JSON body keeps
  `package_id`, `expected_expansion_id` and `expansion_id`, and the
  listener forwards it unchanged after the bearer and paired-target checks.
  A `target` query must name this kit. Slot writes, presentation edits and
  all other library PUTs stay unavailable.
- `GET /api/v1/library/attract` for idle stills and kit-safe motion preview rows
  (video handles are not decoded on kit).
- `GET /api/v1/presentation/games/{id}` for a validated catalog game ID (cover
  handles, `logo_id`, `marquee_id`, studio, players, screenshots, `video_id`). Optional
  `rating`, `completion`, `portable`, `series`, `related` / `related_ids`, and
  `collection` decode when present.
- `GET /api/v1/presentation/artwork/{handle}` for 64-hex catalog or metadata cover, logo, and marquee handles.
- `GET /api/v1/mesh/content/source` and `GET /api/v1/mesh/content/object`
  for one `id` query. These reads are admitted for any enabled configured
  kit, not only the foreground selected target.
- `GET /api/v1/session` and `GET /api/v1/status` for the requesting paired
  kit. An optional `target` query must name that same kit.
- `GET /api/v1/session/input` for the requesting paired kit.
- `GET /api/v1/launcher/nds-frame` for one read-only stacked DS frame.
  Use `hostclient.Client.NDSFrame` with the session returned by this
  paired listener. The request accepts no query or body. It binds the
  configured target name and ID, host session, input attachment, runtime
  instance, package and generation. A successful response echoes the
  binding and includes the frame sequence. Its body contains 294,912
  RGB24 bytes, 256×384 pixels with the top LCD first. Discard a pending
  result when the observed attachment changes.
- `POST /api/v1/session/launch` with the existing `{"game_id":"pong"}` body.
  The listener sets `target` to the requesting kit; another kit's play is preserved.
- `GET /api/v1/session/disc` reports how much of a PlayStation, Mega CD, PC Engine CD,
  Dreamcast or CD32 disc, or of a core entry's hard disk or CD, the host has copied to the kit: `game_id`, `done_bytes` and `total_bytes`. An empty
  `game_id` means that no copy is running.
- `POST /api/v1/session/stop` with no body, scoped to the paired kit. An optional
  `target` field must match the paired kit.
- `POST /api/v1/launcher/input?session_id=<session_id>` remains the host
  listener's controller stream. Kit tenfoot does not call it for a gamepad
  or USB keyboard plugged into the kit. Those devices write raw input frames
  to `/run/fogcast/local-input.sock` while a runtime core is bound.

Responses for the existing routes retain the existing public API schema. There
are no settings, filesystem, development-RBF, input-detach, or arbitrary proxy
routes on the launcher listener. Missing/invalid authentication returns 401,
identity mismatch returns 403, and unavailable routes return 404.

## Controller stream

This stream is not the kit-local pad path. A gamepad or USB keyboard on the
kit writes `/run/fogcast/local-input.sock` and does not open the POST below.
The route stays for a pad on another machine. The host delivers that pad on
the kit input stream of the session that owns the play. When the host has
observed that this stream is unavailable and cannot reconnect, a new
`POST /api/v1/launcher/input` or `POST /api/v1/session/input/event` returns
503 `INPUT_UNAVAILABLE` with `no live input stream`. An already-open launcher
stream ends when a subsequent event encounters the loss or its read timeout
expires; its initial ready response does not acknowledge individual events.
The ready response does not acknowledge individual events. Clients that need
receipts request `receipts=1` as described below.

A single-event `POST /api/v1/session/input/event` and each launcher event wait
for a correlated bridge receipt. It confirms that the bridge sink accepted the
emitted frames under its current focus policy; some mappings emit no frames and
some accepted events are intentional no-ops. The receipt does not establish
guest consumption. An uncertain write,
sink rejection or missing receipt returns 503 `INPUT_UNCONFIRMED` for the
single-event route: the event may have applied. The host closes its connection
without replay, clears its held-input snapshot and attempts to stop the bridge;
the error does not confirm remote release. Waiting adds a bridge round trip to
each event. An explicit timed key tap probes support and requests one
generation-bound operation with a 60 ms target-side hold; its receipt confirms
target sink acceptance, not guest consumption or a hardware timing bound.
A tap refused by the target sink before any press is posted replies with
`InputFlagReceiptRefused`, keeps the input stream open, and returns 409
`INPUT_REFUSED`; post-press or unconfirmed failures still close the stream and
return 503 `INPUT_UNCONFIRMED`.
Unsupported bridges receive no tap press; taps require neutral
remote controls so a disconnect cannot release another remote hold. Separate
event requests still have
transport jitter. Against
an older kit bridge, ordinary session attachment still succeeds, but the first
confirmed remote event fails closed before dispatch; install compatible kit
software for remote play. The kit does not
fall back to the host route when its local socket is down.

An attached input status contains `session_id`, a non-secret hexadecimal
attachment identifier, and optionally `source` (`launcher` or `desktop`). The
identifier grants no bridge authority. A successful game launch includes this
input status in its response; the launcher can also read current session/input
status. A subsequent launch/input attachment rotates the identifier, including
when the same game launches again.

Open the input POST with a streaming request body. The host supports HTTP/1.1
full duplex and immediately flushes a single response line:

```json
{"ready":true,"session_id":"..."}
```

The request body is newline-delimited JSON. Send normalized `remoteinput.Event`
values (the same numerical enums used by the existing bridge client):

```json
{"event":{"Device":1,"Kind":1,"Action":1,"Code":104,"Value":0}}
{}
```

The first example presses gamepad A; `{}` is a heartbeat. Send a heartbeat at
least every 250 ms while idle. The host validates each device report,
bounds each line to 4096 bytes, and ends the stream after one second
without a complete line. See [DS stylus](#ds-stylus) for absolute touch.

For event receipts, add `&receipts=1` to the POST URL and require the ready
response to include `"receipts":true`. Give each event a strictly increasing,
nonzero integer `sequence` in the request, and read the matching response line:

```json
{"sequence":1,"event":{"Device":1,"Kind":1,"Action":1,"Code":104,"Value":0}}
{"sequence":1,"status":"accepted"}
```

`accepted` means sink acceptance as described above. `unconfirmed`, an absent
receipt, or a closed stream means the event may have applied; do not replay it.
The host closes the stream after an unconfirmed event. Clients using the original
stream get no individual responses and must not infer delivery from a successful
request-body write or the initial ready response.

A source is exclusive. Another stream, or a desktop producer that already sent
input, causes 409; a second client does not detach or take over that source. While
a launcher source is attached, ordinary desktop `SendEvent` calls return busy.

Close the request body when the controller disconnects, the session changes,
or the client exits. On EOF, timeout, malformed input, or cancellation, the
host closes the source's authenticated bridge transport; the bridge releases
held controls and the host discards its input snapshot. A later source can
reconnect the same bridge attachment, but no old held state is replayed. Delayed
events and delayed cleanup from an old source cannot affect its replacement or
a later game. The stream connection is closed rather than reused.

A client that opens this route must monitor stream completion, re-read current
session status, and establish a fresh source after reconnect. It must discard
queued input across that boundary. Kit tenfoot does not open this route for
kit-local pads or keyboards. Its Stop chord remains `POST /api/v1/session/stop`.
Failures of that Stop stay visible and retain the retry path.

## DS play in the paired SDL launcher

Run the SDL3 build of `fogcast-tenfoot --config ./launcher.json` on the
external display. Pair with a DE25 and install a compatible DS package.
In Systems, choose **Go to Home** after installation. Add your card
folder in **Games folders** on the host. Folder discovery recognises
both `Nintendo DS` and `NDS`, including under `Games`. Extract ZIP files
to raw `.nds` files in a configured folder. The folder watcher picks
them up on its next scan.

Home and Game info show **Set up DS** for an available raw card
when the host has a package compatible with the paired kit. The launcher
checks the package list once per room, without reading card contents.
If the preferred edition is an archive, Game info also lists available
extracted cards. Choose the region you want. Cards from the same region
show the last six characters of the library ID to tell them apart.

Open the card and choose **Set up DS** in Details. This checks the
current kit and hashes the selected card, even if the earlier lookup
failed and Home still says **Unavailable**. For an archived game, extract the card and rescan the library
first. Select the installed core by version and package ID, choose the
save chip type and size for this card, and confirm **Play**. Back returns
to the previous choice.

After an active launch, this launcher marks the save size **Last used**
and highlights it next time you open the same card. You can pick a
different size before confirming Play. The marker records your choice
even if the game never wrote a save.

The game expects a particular chip. A wrong choice can leave the
screens blank or prevent saving. The first three sizes use EEPROM
and the larger three use flash. For the original homebrew, use
**EEPROM 512 bytes** for Beacon, **EEPROM 64 KiB** for the EEPROM
test and **Flash 256 KiB** for the flash test. Once the card has
saved data, choose the same capacity on each launch. A different
card at the same library path gets its own save.

The host checks the card digest again at launch. If the file changed,
retry opens the same edition for a fresh selection. The launcher cannot
choose BIOS or firmware files. See [DS system media](ARCHITECTURE.md#normal-fpga-game-launch)
for host configuration and the command-line equivalent.

The play view shows both screens in order.
It reads at most ten raw frames per second. The kit continues to present
the game on HDMI. Audio stays on the kit.

Click or hold the left mouse button on the lower screen to touch it.
Drag while holding the button to move the stylus. Leaving the lower
screen ends the stroke. Start a new press to touch again. For games that
read the stylus once per frame, the launcher holds the last tap position
for at least 50 ms and leaves at least 20 ms between a confirmed lift
and the next press. Button changes on the same control also have a
20 ms minimum interval. Losing focus cancels queued taps.

With player one's gamepad, move the right stick to aim on the lower
screen. Squeeze the right trigger to touch and hold it while dragging.
The pointer starts in the center. A light tilt moves it slowly. It turns
gold on contact and hides after three idle seconds. The mouse and gamepad
cannot take over each other's strokes. Release the trigger before switching
devices. The pointer appears only on the launcher.

| External keyboard | DS control |
| --- | --- |
| Arrow keys or W A S D | D-pad |
| Z, Return or Space | A |
| X | B |
| C | X |
| V | Y |
| Q and E | L and R |
| Hold L or press the left stick | Close the lid |
| Hold M or press the right stick | Simulate blowing into the microphone |
| Tab and Shift | Start and Select |
| Backspace | Stop the session |

Q quits while browsing. It cannot quit the launcher while DS play is
starting, running or waiting for Stop to finish. Release the key and
press it again if you held it before input connected.

Player one's mapped digital gamepad buttons also work. Guide stops DS play,
as does Select + Start when that shortcut is enabled. Both work even if
capture stalls. If Stop fails, release the buttons and press the shortcut
again to retry. Release held buttons after changing focus or reconnecting
a controller.

The DS board has eight gamepad bits. The launcher combines keyboard and
pad holds before sending X, Y, L and R through the active HID keyboard
interface as A, S, Q and W. On packages with lid and microphone controls,
stick clicks and the L and M keys use HID L and M. Release to open the
lid or stop blowing. The microphone uses synthesized noise. The launcher
does not record audio.

The keyboard, pad and pen share one paired input stream, so you can hold
a direction while drawing. The launcher waits for a new frame before
accepting input if capture stalls for a second. A sleeping DS stops
publishing frames. If the lid is the only confirmed control held, the
launcher keeps it closed until release. It blocks other input until a
new frame arrives. Stop remains available. Losing window focus,
switching sessions or losing the lease ends control. A missing
acknowledgment closes the stream without replaying input. The separate
monitor remains read-only.

## DS stylus

On a paired external launcher, start with a running DS game in play
focus. Use its provisioned `launcher.json` for the host origin, target and
bearer. Keep the file private. The command rejects `--api` and `--config`.

```sh
fogcast nds-touch ./launcher.json status
```

Check the playing session and use its reported `session_id` for each gesture.
The same identifier is `input.session_id` in the session launch response.
For example, if it is `ab12`, tap the center, then draw a line with a bend.

```sh
fogcast nds-touch ./launcher.json ab12 tap 128 96
fogcast nds-touch ./launcher.json ab12 drag 32 150 128 32 224 150
```

Coordinates are native lower LCD pixels, x from 0 to 255 and y from 0
to 191, with the origin at top left. A drag accepts two to five points.
The command inserts intermediate positions up to eight pixels apart on
each axis and holds both endpoints for at least 60 ms while acknowledged.
It uses the stacked 1280×720 presenter. A tap holds for 60 ms.

Each gesture rechecks the paired DS attachment and claims its exclusive
input stream. A busy controller or changed identifier stops the command.
The command sends a neutral lift before closing. Ctrl-C requests a lift
while the stream is healthy. If a receipt is lost the command closes the
stream for host cleanup and reports the uncertainty. Check play before
deciding whether to try again. `accepted` counts bridge acknowledgments,
including the lift. The game may ignore input while a menu has focus.
