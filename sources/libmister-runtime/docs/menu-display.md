# Local menu frame presentation

This is an explicit diagnostic/library presentation path, with host software
coverage and a Kit A diagnostic (archive DeanoC/fes#959)
of granted-slot presentation; the earlier
[exact-artifact kit diagnostic pass](../../../docs/validation/2026-09-28-native-menu-kit-presentation.md)
covered the retired copy path. Product-image acceptance remains pending. The FES image now installs and selects
a described menu package for daemon startup. The sealed splash remains the boot
and failure fallback. A daemon started without a menu selection stays on splash.

Only `fes.menu` format 2 with required fixed video, HPS DDR and menu-display
1.0 interfaces, optionally menu-blitter 1.0 or 1.1, and optionally
`fes.audio.pcm-s16-stereo-48k` 1.0, can be configured. It is idle
firmware, not a game. A minor 1 or later declaration receives the larger
blitter grant; a minor 0 declaration receives only the ordinary two-slot CPU
grant. Normal package programming, build identity and boot-latched DDR
admission still apply.
The blitter command-list path has host software coverage; exact-artifact kit
acceptance, including the 80 MiB target mapping, remains pending.
`src/native/menu_admission.hpp` lists the interfaces `CheckMenu` admits. The
binary carries that list in its `.fes_menu_interfaces` section, and kit
software packing publishes it in the bundle manifest, so an image can refuse a
runtime that would reject its menu
([image compatibility](../../../docs/kit-software-releases.md#image-compatibility)).
Admit and list a new menu interface in the same change.
The window is mapped through the [fes-window driver](../../../image/kernel/fes-window/README.md),
which the runtime loads from its software release and which refuses a window
overlapping System RAM (see [architecture](../ARCHITECTURE.md)).

Protocol 2 uses the existing local Unix socket. Configure while idle:

```json
{"protocol":2,"operation":"configure_menu","package_path":"/absolute/package/path","package_id":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}
```

The example identity is syntax only. Status adds `menu_display` when a menu
has been configured or has unavailable/error evidence. Its generation is
independent of gameplay `generation`; absent means no menu configuration.
Geometry is fixed: 1280×720, stride 5120, `byte_count` 3,686,400, two (`slots`)
4 MiB (`slot_bytes`) slots in `format` `bgrx8888`: XRGB8888 words, bytes
B, G, R, X. X is the pixel's alpha: idle MENU ignores it, and a session plane
blends with it as premultiplied alpha, so clients write 255 where a pixel is
opaque. The client draws straight into the slots; the runtime copies no
frame.

### Mapping lifetime

An allocation-backed adapter can report `menu_display.frame_mapping: true`.
That generation requires a `menu_frame_grant` request with `frame_mapping: true`;
the grant reply repeats the flag. The runtime refuses a missing agreement
before duplicating a grant descriptor. This mode does not support the blitter.
An absent flag keeps the existing persistent-window contract and request.

For a frame mapping, the client closes its received descriptor and unmaps its
view before sending `menu_frame_commit`, including before waiting for a failure
reply. The runtime's own reference retains the allocation and submitted pixels.
The next frame obtains a fresh descriptor for the same generation; slot and
damage history remain valid across that remap. Merely inspecting a grant leaves
no client mapping. A failed unmap refuses the commit and retains the mapping for
explicit cleanup. The client must also release a mapping on preparation failure.

This matters because frame failure can recover idle before replying. A peer VMA
must not prevent the kernel from retiring allocation references during that
recovery. Kernel exclusion remains authoritative; this agreement never permits
discarding another peer's references. DE10 keeps its persistent cached window.
The protocol and client implementation exist; the DE25 adapter and production
factory remain unfinished, with no new hardware acceptance.

### Grant

Each menu or session-plane activation grants both slots through fes-window and
fills them black. A client asks for that grant once per generation:

```json
{"protocol":2,"operation":"menu_frame_grant","expected_generation":1}
```

The response carries one `SCM_RIGHTS` descriptor, the grant file, and
`menu_frame` with the generation, `format`, `slots` and `slot_bytes`. Map it
shared and read/write: slot *n* starts at *n* × `slot_bytes`. The mapping is
cached. Every process's mapping of the grant ends when the runtime revokes it
(see Lifecycle); a later access raises SIGBUS. A new generation needs a new
grant.

A menu package with `fes.video.menu-blitter` gets a larger grant, and its
`menu_frame` adds the layout of the
[blitter](../../mister-packages/docs/application-io.md#menu-blitter-11):

```json
"blitter":{"minor":1,"list_offset":8388608,"commands":32768,"command_bytes":32,"heap_offset":16777216,"heap_bytes":67108864}
```

`minor` is the menu-blitter minor the firmware declares, which names the ops
it runs: minor 1 adds EXPAND. A client must not send an op its firmware's
minor lacks; the blitter faults it.

Map `heap_offset` + `heap_bytes` (80 MiB) from offset 0 to use the blitter.
The client writes command lists and BGRA textures there, and the blitter
writes X as 0, which idle MENU ignores. A client that draws only CPU frames
can ignore `blitter` and map the slots as on any grant. Any socket peer may take
the grant, as any peer may present, launch or Stop. The mapping covers both
slots, so the slot rules below are the client's contract: the runtime checks a
slot only when a commit names it, and refuses the displayed one.

### Frames

After activation, DE25 MENU has a validated black scanout before its presenter
submits a frame. `capture_frame` exposes that initial state as an all-black
RGB24 image with logical sequence `0` while MENU is idle or loaded as the active
`fes.menu` package. The two hardware bootstrap frames are hidden from the
logical sequence. Sequence `0` therefore means the safe-black initial frame is
displayed, not that no frame can be captured.

A frame uses two JSON lines on **one connection**:

```json
{"protocol":2,"operation":"menu_frame_begin","expected_generation":1}
{"protocol":2,"operation":"menu_frame_commit","generation":1,"slot":1,"written":[[96,50,32,10],[600,500,8,8]]}
```

Begin returns `menu_frame` with the generation, `slot`, the one scanout is
not showing, and `preparation`, which counts the generation's begins from 1.
The client draws into that slot only between this response and its commit;
the first frame after a grant goes to slot 1 and slots alternate after each
presented frame. Commit names the same slot and, optionally, the
1–16 `[x,y,w,h]` rectangles inside 1280×720 it wrote. Without `written` the
whole frame counts as written. The client tracks what each slot holds: a slot
two frames old needs this frame's changes and the previous frame's.

On a blitter grant the commit can name a command list instead, and the heap
bytes it uploaded since its last frame as 1–16 `[offset,bytes]` window ranges
inside the heap:

```json
{"protocol":2,"operation":"menu_frame_commit","generation":1,"slot":1,"list":{"first":0,"count":819},"uploaded":[[16777216,65536]]}
```

The client writes the list and uploads between begin and commit. Every peer
shares the heap, so a client can keep textures there across frames only while
no other peer has begun one: when a begin's `preparation` is not one more than
the client's own last, it must upload again everything it draws. The runtime
writes back the list's commands and the uploads, checks that the blitter is
idle, runs it into the slot, waits for its completed count, then submits the
slot as below. The completed count and busy state use separate GP reads, so a
completion between those reads is confirmed with another sample before it can
be reported as a mismatch. Nothing reads the list or the heap once commit
returns.

A blitter grant takes CPU frames until its first list commit. That list is
the client's opt-in: from then on the grant takes only lists, and the blitter
alone draws its slots. A CPU frame's write-back leaves its lines valid in the
PL310, so a CPU write over what the blitter drew could carry those stale bytes
back over it. The rule ends with the grant: a later activation's grant takes
CPU frames again. A list commit with `written`, a list on a grant without the
blitter, and a CPU commit after a list on the same grant are refused without
touching the display.

fpga2sdram reads DDR past the CPU caches, so the runtime writes back the
written regions (`FES_WINDOW_CLEAN`) before it submits the slot. Commit
returns its own `menu_frame` generation, slot, displayed sequence and underflow
count. Those completion fields remain bound to this frame even if current
status changes concurrently. `underflows` is the per-present delta, not the
cumulative hardware counter. Commit also returns `menu_frame.timing` with
`clean_us` (writing back the client's lines), `blit_us` (running the blitter,
0 for a CPU frame), `submit_us` (submitting the slot) and `scanout_wait_us`
(waiting until scanout shows it). These are
diagnostics for frame-time measurement; clients must not depend on them.
A commit naming the displayed slot is refused before any display access.

A healthy present, including one whose counter was already nonzero before
it, reports 0. A tolerated glitch reports the pixels missed during
that present, at most one 720p scanline (1280). The counter increments once
per missing active pixel. Three consecutive presents with any positive
delta, or one delta above 1280, fails that present. The runtime then
reprograms the configured menu, at most twice in ten minutes. The next
failure in that window loads the splash and sets `menu_display.error`.
A later successful `configure_menu` clears the streak and that budget.
Programming and port reset clear the hardware counter, so activation still
requires zero. There is no GP clear. FogCast clients accept a delta at or
below 1280 and refuse a larger one. The runtime and the agent decode this
nested status strictly and must ship in the same image; capability-gated
emission and tolerant decoding are not implemented.
A GP submit ACK is not completion: the runtime waits for displayed sequence
before reusing the previous slot. Only one preparation/submission is outstanding.
EOF or the fixed five-second preparation deadline releases an uncommitted
frame. Accepted frames remain owned through completion or verified containment,
even if the response recipient disconnects.

Grant is one request with one descriptor in its response. All other operations
remain one request/response and permit no FDs, commit included. Extra queued
bytes after a request or commit newline are rejected rather than silently
consumed. Split JSON and ancillary delivery remain in their request phase.
Multiple, misplaced or truncated descriptors are rejected and closed.

### Idle display health

A confirmed present proves that one frame reached scanout. It says nothing
about the next minute. While the idle menu is what is on screen, and no core
session owns the display, a status request paces a live re-read of the
display registers and, where the runtime owns the transmitter, three
read-only ADV7513 registers: `0x42` (hot plug and Rx sense), `0x9e` (bit 4,
pixel PLL lock) and `0x3e` (the detected VIC in bits 7:2; 720p60 is 4). The
re-read happens at most once a second, never on the present path, and writes
nothing. It also runs after that status reply has been sent, never before:
the caller waits on neither the reads nor the recovery a lost picture takes,
and the next status carries the result. A reply is complete at its newline,
which is where a client's round trip ends; the daemon closes that connection
only after the deferred check, so a client that read to end of file instead
would wait the check out.

Status then carries `menu_display.live` with `enabled`, `faulted`,
`quiesced`, `displayed_sequence`, `scanout_frame`, `underflows_total` and
`recovery_abandoned`, plus a nested
`transmitter` object with `hot_plug`, `rx_sense`, `pll_lock` and `vic` when
the transmitter was read. Those four reads succeed or fail together, so they
are one object rather than four optional members. `live.underflows_total` is
the hardware's absolute counter since the display was programmed, not the
per-present delta the sibling `menu_display.underflows` carries: the
one-scanline per-present cap does not apply to it. The whole `live` member is
absent until a check has measured something: absent is "not measured", not
"healthy". A health transition is logged once, under operation
`menu_display_health`. The displayed sequence advances with every present and
is logged but is not itself a transition; the verdict that it no longer
matches the committed frame is.

`live.displayed_sequence` is a sample: the register as that check read it,
kept for the kit log and for diagnostics. It is not something a client
compares against the sequence its own present returned. The check runs about
once a second and a present happens whenever the UI changes, so after any
present the published sample is one behind the committed frame until the
next check; a client subtracting the two calls a healthy display lost,
uploads a complete frame to "recover", and advances the sequence with that
present.

How often that repeats is timing this code does not control. The sample is
refreshed only by the check that follows a status reply, and that check is
paced to one per second whoever asks for it, so a client whose own status
stream is effectively the sole driver of the check measures before every
present it provokes and can stay one behind indefinitely. Any other status
traffic at another phase refreshes the sample after the present instead and
ends it. A failing read can extend it, but not unconditionally: a check whose
display-register read fails consumes its pacing slot and deliberately
publishes nothing, so the sample stays frozen. For presents to keep moving the
committed sequence meanwhile, those same reads have to be succeeding on the
present path -- `PresentMenuSlot` commits the sequence only after its own
`ReadInfo` succeeds -- so a frozen sample alongside advancing presents needs
failures intermittent enough to hit the deferred checks and miss the presents
between them. A failure of the transmitter reads alone does not freeze the
sample at all: `ReadIdleDisplayLive` still publishes the display half.

What was measured, on 2026-11-13 on Kit B against image
`179affbbd949d38652742a35735acf5cc9754043ab70157aa51b6cc6a1eed018`: two
activations each of runtime commit `b9f7052617b33b42067f5f9842af2add5132e0fa`
(the pre-verdict head, kit-software bundle `0360cfc3`) and
`1f5616b6b4e18232e2a5e5c85b4263b3dc1f56fd` (bundle `b765ee45`), with a UI
change driven by injected key presses and the committed sequence sampled once
a second for twenty seconds either side. The one-behind sample is real and was
observed directly on `1f5616b6b` -- `live.displayed_sequence` 67 against a
committed 68, converging on the next sample, with the verdict reading
`unknown` at that moment. No extra presents appeared on `b9f705261` in that
configuration. That run does not bound the cost either way: a client sampling
status is itself what drives the check, so the instrument is in the causal
path and the measurement cannot say how often the phases line up on a kit
nobody is polling.

`live.scanout_frame` is that comparison, made inside the check where
`live.displayed_sequence` and the committed sequence are read in the same
breath. It is `"matching"` when scanout is showing the committed frame,
`"mismatched"` when it is not, and `"unknown"` when no measurement describes
the frame now on the wire. It reports that comparison and nothing else. A
display that is down for another reason is first disabled, faulted or
quiesced, and the check tests those before the sequence; those facts are on
the sample in their own right, and the verdict does not restate them. It also
does not speak for the transmitter: a display whose pixel PLL is unlocked, whose
sink sense is gone or whose mode is not 720p60 is still scanning out the frame
the runtime committed, so the verdict stays `"matching"` while the runtime
recovers that loss itself through the bounded reactivation below.

Every write that moves the committed sequence sets the verdict to `"unknown"`,
because the committed frame has moved and the last check never saw the new
one: the present commit, hiding a session plane, and the quiesce inside the
session-plane failure path. The published status copy is dropped on the
present path too, not only the runtime's internal one -- a check is what
refreshes that copy, it is up to a second away, and without the drop a reply
read after a present would carry a verdict measured against the frame before
it. Only the verdict is dropped -- the rest of the sample, `enabled`,
`faulted`, `quiesced` and `recovery_abandoned` above all, stays published,
since a client that sees no live reads at all goes back to presenting into a
loss the runtime gave up on.

A client treats only `"mismatched"` as a loss: an unknown verdict costs at
most one more probe interval before the next check speaks, and that is the
direction to err in. That bound assumes the checks keep reading. A check whose
display-register read fails publishes nothing at all, deliberately, so that it cannot
retract a give-up that is still in force, and the verdict then stands at
whatever the last successful check or the last present left it for as long as
the reads keep failing. The same failure fails presents, so a client learns of
it through `available` and present errors rather than through this member. The
member is absent from a runtime older than the verdict, which reads the same
way.

The read is paced at most once a second, and a successful menu program starts
that interval, so the first read of a freshly programmed display is one whole
interval later. The pixel PLL and the sink's detected mode need frames to
settle after bring-up, and a reading taken at the activation moment would
call a healthy display lost.

Bring-up itself holds one of these three. `hdmi_verify` polls the ready link
and the pixel PLL behind it to the caller's deadline and fails if the PLL
never locks, because 0x9e bit 4 tracks the lock to the board's own input
pixel clock: unlocked behind a ready link is the board failing to feed the
transmitter, which no attached display can cause and which no later reading
makes better. The detected VIC is sampled on the same pass and deliberately
not required there, because this check owns that verdict: a wrong mode gets
the bounded, latched reactivation described below rather than a refused
bring-up, which would leave the kit with no menu and, on the core path, no
core. An unreadable 0x9e leaves the PLL unenforced instead of
refusing a picture that may be good -- the same policy this check applies to
the same read -- but only while nothing has measured it unlocked: once a
readable 0x9e has reported no lock, that is a measured fact about the board
and a later unreadable register does not retract it. An unreadable 0x3e costs
only the diagnostic, because the VIC decides nothing there. A spent budget is
not an unreadable register and stays fatal. Every failure names the register
it failed on and carries the sample it refused on, with each field reporting
only what that sample read, which the three episodes behind this work did not
have.

Enforcing the PLL at bring-up does not make this check redundant for it. The
link can go ready and the PLL can lock and then be lost, and only a reading
after bring-up can see that.

A scanout that is disabled, faulted, unexpectedly quiesced or showing a
sequence other than the committed frame is a lost picture at once. An
unlocked PLL, a lost Rx sense or a mode that is not 720p60 is a lost picture
on two consecutive readings, because those three settle over several frames.
A loss takes the same bounded reactivation as a failed present: at most two
menu reprograms in ten minutes. Once that budget is spent the loss is logged
once and the display is left exactly as it is; nothing retries in a loop, and
nothing is reprogrammed while a core session owns the display. A register that could not be read is not evidence of a loss and only logs; a display
that cannot be read at all is logged on the first such sample and again when
it becomes readable, not on every tick in between. Such a check also
publishes nothing: `live` keeps whatever the registers last answered, because
an unmeasured sample would otherwise overwrite a measured one and retract a
give-up that is still in force. On DE25, where the display reader also owns
and latches faults on its scanout allocation (`LinuxDe25Menu::ReadInfo` / `Share`),
a failed read against a faulted, unbootstrapped or retired allocation is treated
as a lost picture rather than a transient bus miss: it publishes an unready
faulted `live` sample (`enabled: false`, `faulted: true`, `scanout_frame:
"unknown"`), enters the same bounded reactivation/latch path, and clears
`menu_display.available` with the underlying error if reactivation is latched
or the budget is exhausted (as does `menu_frame_grant` if it encounters an
unready allocation).

That budget window slides, so a condition a reprogram cannot clear would
otherwise interrupt the idle Home twice every ten minutes forever. A
reactivation records the reason it was spent on; if the next check reports
the same reason, it is latched, logged once under phase `latched`, and spends
no further budget until a healthy read clears it.

A DE25 has no splash, so a spent budget there ends in `reboot_required` and the
kit stays unusable until its software restarts. A stall of the shared memory can
underflow a healthy DE25 display at any time. Once a reactivated display has
been seen good over at least one second (`kMenuSteadyMs`), by completed
presents or healthy checks, the next failure therefore starts a new budget.
A display that fails sooner after each reactivation still ends.

Both give-ups -- a latched reason and a spent budget -- publish themselves as
`live.recovery_abandoned`. It is the runtime's verdict rather than a register
read: true once this loss will get no further reactivation, false on a
healthy display, false while a transmitter loss is still settling, and false
while the loss is still eligible for one. A healthy read clears every latch
and with it the flag. The field exists because a client that sees a lost
picture and nothing else would present to force recovery, and that present
would spend from the present path exactly the budget the idle check withheld,
or clear the menu package and drop the kit to splash. A client must therefore
not present to recover an abandoned loss while it is set. It must not pull a
supervised readiness marker down over it either: that marker is what stops
and restarts the kit's software group, so withdrawing it would restart agent,
runtime and launcher every few minutes, reprogram the same dead display on
every restart, and block the bundle activation that could ship a fix -- the
reprogram loop this policy gives the loss up to avoid. The kit log names the
loss, and the picture stays gone until the hardware changes.

FogCast's probe of an unchanged frame requires `live.enabled`, no
`live.faulted` or `live.quiesced`, and `live.scanout_frame` not
`"mismatched"`. It does not compare `live.displayed_sequence` with anything
of its own. A runtime that measures the display but publishes no
`scanout_frame` is older than the verdict, and the probe falls back to the
sampled sequence there, as it does to the cached
`menu_display.displayed_sequence` against a runtime that reports no `live`
at all. Anything else sends a complete frame instead of acknowledging one -- unless
`live.recovery_abandoned` is set, where it sends nothing at all and keeps
probing on its interval, so ordinary presenting resumes on the first status
that clears the flag. The recovery present FogCast sends when a backoff
expires carries an unchanged frame too, and it is refused the same way, on
the status read for that present rather than on an older one: the failure
that armed the backoff is also what can have hidden the verdict until then.
A frame whose pixels actually changed is still presented, and readiness is
deliberately left where it was. An older runtime never sends the field, so it
behaves exactly as before.

### Lifecycle

Game launch, contained diagnostics and Stop revoke old menu generations.
Launch, core-data access, Stop, contained development load, idle recovery,
session-plane hiding and `configure_menu` wait up to two seconds
(`kMenuFrameMutationWait`) while a frame is being drawn or presented, from
begin to the end of its commit. New frames are rejected while that wait holds.
The operation then uses its normal busy checks. Before it quiesces menu
firmware or programs another core it revokes the grant: every mapping ends and
the grant's lines are written back, so no process writes the window, and no
dirty line is evicted into it, once a core owns it. A client still drawing past
the wait faults on its next access and fails that frame. A failed present
revokes the grant too. Stop restores an explicitly configured menu with a new
generation, a new grant and black slots. On a menu kit, Stop reprograms the
FPGA, blips HDMI, and can end in `reboot_required` if the menu reload and the
splash reload both fail. Stop from splash idle remains idempotent. A present
that misses completion, trips the underflow limit or faults the blitter
reactivates the menu within the budget above before using the splash path. A
blitter fault holds until execution reset, so reprogramming is its recovery.
Failed containment requires reboot.

## Output refresh rate

```json
{"protocol":2,"operation":"display_refresh","refresh_hz":50}
```

Takes 50 or 60 at any time, including during a session, and changes no frame
or generation. The runtime remembers the rate and gives it to each DE25 core it
loads, since every FPGA configuration starts at 60 Hz. `unsupported_interface`
means what is loaded now, its kernel or a DE10 outputs 60 Hz only; the rate is
still kept for a later DE25 core that offers it.

## Display EDID

```json
{"protocol":2,"operation":"display_edid"}
```

Answers `"display_edid":{"result":"complete","edid_hex":"00ff..."}` with the
first 256 bytes the display gave the FPGA, unchecked: the client verifies the
header, checksums and extension count. `result` is otherwise `reading`, `none`
(the display has no EDID) or `no_acknowledge`, without bytes. The FPGA reads
the display again after every hotplug. `unsupported_interface` means the loaded
design, its kernel or a DE10 does not read the EDID; that is the case during
most DE25 sessions, and says nothing about the display.

## In-session display

An active simple-computer or computer package with required
`fes.video.session-display` 1.0, its shared plane
`fes.fabric.video.display-plane` 1.0 and `fes.memory.hps-ddr` 1.0 exposes the
same frame transport. The plane blends the slot pixels over the machine
picture, with X as premultiplied alpha; an opaque frame replaces it. Open/return uses the active
core identity, not the frame generation. Each request names whether the plane
is shown and who receives input:

```json
{"protocol":2,"operation":"session_display","expected_package_id":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","expected_generation":7,"visible":true,"focus":"launcher"}
{"protocol":2,"operation":"session_display","expected_package_id":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","expected_generation":7,"visible":true,"focus":"machine"}
{"protocol":2,"operation":"session_display","expected_package_id":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","expected_generation":7,"visible":false,"focus":"machine"}
```

A shown plane with `"focus":"machine"` composites while the machine keeps its
keyboard and controllers, as a surround does. A closed plane with launcher
focus is invalid.

Status carries `session: true`, `core_generation: 7`, `focus` and the machine picture
rectangle `picture: [x, y, width, height]` in `menu_display`, alongside the
active package ID and fixed geometry, while the plane is closed. While an
arcade game is paused by its own Pause button, `paused` names the pad button
that ends the pause (`"l"`). Admission
refuses a session display that does not declare the shared plane, such as ZX81
1.5.0, before programming. Load then requires the plane to report pixel format
2 and a picture inside the frame; idle MENU must report format 1.
`available` becomes true only after successful open, which grants the plane's
slots afresh, keeping their pixels, under a fresh nonzero
`menu_display.generation`. A repeated open with the same focus is
idempotent. Moving focus on a shown plane keeps that generation, its grant and
any preparation. Close sets
availability false and generation zero, revokes the grant and the preparation,
and requires a new generation and grant after the next open. Stop and replacement also revoke outstanding display ownership. The
frame generation never follows a replacement core automatically.

Taking launcher focus neutralizes held ZX81 keys and suppresses navigation
keys while the launcher holds it. A single-gamepad session also mutes button
snapshots; controls observed under launcher focus stay suppressed until they
are released, so later snapshots cannot restore them. The native adapter owns
that gate and status reports it. The first complete submitted frame becomes
visible at a frame boundary. Close and frame failure disable and drain the
plane without holding execution or resetting the computer. A sticky reader fault does not
prevent proof that the disabled plane is drained. On an ambiguous GP exchange,
the adapter realigns from the live ACK and verifies the same package identity
before the distinct quiesce operation. It never repeats a submission, programs
idle or retires the active machine to recover the display. The error remains
in `menu_display.error`. If close or a failed frame cannot prove drained state,
the runtime keeps launcher focus and continues suppressing machine keys until a
later request succeeds or the machine is replaced/stopped. Media mutations and display frames share the runtime busy
fence; close and Stop use the same bounded frame wait.

The combined ZX81 display has a
[frozen image/HDMI diagnostic](../../../docs/validation/2026-10-02-zx81-session-display.md)
with a ROM-backed BASIC program preserved during visible tape arm/eject.
Keyboard and controller events used Linux evdev injection. Physical operator
input, controlled clock/service faults and expansion/audio acceptance remain
separate; existing idle-menu evidence does not qualify a later ZX81 artifact.

## Pattern client

Build with `make menu-pattern-client`. It uses the daemon protocol only:

```sh
build/tools/menu-pattern-client --socket /run/mister-runtime.sock \
  --package /absolute/package/path --package-id ACTUAL_PACKAGE_ID --frames 120
build/tools/menu-pattern-client --socket /run/mister-runtime.sock --seconds 600
```

The default is 120 frames at about 30 submissions/second. `--seconds` explicitly
selects a sustained, bounded run (maximum one hour); it cannot combine with
`--frames`. `--interval-ms 0` removes pacing for an explicit stress run.
Patterns alternate full-color bars, fine pixel/row boundaries, a top-row
sequence marker and a final-column row/sequence marker. It maps the grant once
and draws every frame whole into its slot. On a blitter grant it writes the
same pattern as 819 FILL commands and commits that list, and it reports
`blitter=1` and the average `blit_avg_ms`. Its first list switches that grant
to lists, so a client that draws only CPU frames on the same generation has
its commits refused until the next activation. tenfoot draws lists on a
blitter grant, so it keeps drawing after the pattern client. The client checks generation,
geometry, format, the grant, completion sequence and an underflow delta of at
most one scanline, and prints frame count, elapsed time,
average/maximum commit latency and its own CPU/RSS. Measure daemon CPU separately
for hardware acceptance. The diagnostic does not restore idle configuration;
the kit operator owns restoration and lease release.
