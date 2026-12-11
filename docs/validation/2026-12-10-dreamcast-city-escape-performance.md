# Dreamcast City Escape performance priorities

Start with the SH-4 submission gap and profile Holly raster in parallel. Keep
TA list walking third unless the joint trace shows that it owns a substantial
part of the gap. These are three proposed workstreams for stock City Escape,
separate from the existing Holly fidelity and fit work. The initial pass uses
retained traces and host replay only. It needs no kit or Quartus slot.

## What the evidence says

| Evidence | Result | What it establishes |
| --- | --- | --- |
| Signed J8G `a292a9517`, 198 adjacent intervals | 3.31 frame writes/s. Median previous writer DONE to next raster BEGIN was 224.20 ms. Median BEGIN to writer DONE was 76.38 ms. The pre-raster gap accounted for 74.84% of total measured ticks. | The larger wall-time opportunity is before raster. Render writes are not HDMI scan fields. |
| Separate short J8G capture, 126 joined intervals | The median writer DONE to applied `STARTRENDER` was bracketed at 185.31–187.73 ms. The largest upper bound from applied START to BEGIN was 3.01 ms. | Holly was not sitting on an applied kick for 200 ms. The native split between CPU progress, WRAM, TA and guest gating is still unmeasured. |
| Pinned Flycast, two exact guest windows | VBlank-IN to START was 448 modeled SH-4 ticks in both windows, with the queue ready and the busy guard clear before the kick. | Trace readiness and IRQ entry separately. This is a guest-time ordering reference, not a native latency or a matched retail pose. |
| Stock scene replay on `6d03a7729`, turns 7300 and 7301 | BEGIN to DONE was 56.24 and 56.10 ms at modeled 100 MHz with always-ready texture and pixel sinks. The passive observer preserved replay cycles, all 307,200 RGB565 pixels and the ordered scene-write stream in both turns. | The raster pipeline is a second large target even without external texture-offer or pixel-sink stalls. The model omits the physical writer and is not a native FPS estimate. |

The long J8G capture's texture-offer and writer-offer unready counters have a
per-frame sum with a median of 9.67 ms. The sum upper-bounds the time flagged
by either counter even if they overlap. It does not bound all memory costs or
predict the speedup of a redesign. A 2 ms improvement is under 1% of the
roughly 302 ms mean writer interval. Look for sustained bottlenecks before
spending fit budget on short local wins.

## 1. SH-4 and work RAM

**First question.** In the first 75 ms after writer DONE, shared WRAM was
unready in 593 of 1,774 short-capture samples, with no observed TA store-queue
offer in that band. This is a priority signal, not a CPU-owned stall
percentage. Start with D-cache operand service. Split actual CPU grant,
first response, logical refill tail and dirty victim writeback. Count
retirement and other CPU progress alongside them.

**First handoff.** Reuse the GAPC marker and slot-accounting path. Prove with
two host replay schedules that adding latency to a known CPU-owned WRAM
transaction changes the corresponding bucket without changing retire order
or result bytes. Keep shared or unowned offers separate. Prepare one
writer-DONE-to-next-START histogram with 0–75, 75–150 and 150+ ms bands and
leave live collection pending. Coordinate the SQ and IRQ markers with the
TA owner. [Existing GAPC host workflow](../../sources/misteross/boards/de25nano/dreamcast/README.md#private-gapc-gap-attribution)

If FPU time dominates the later submission band, split in-flight FTRV,
FSRRA and other FP operations before changing them. In the reduced
512-vertex transform/submit replay with paired FTRV, FP states accounted for
42.1% of CPU clocks and SQ wait for 24.0%, versus 0.9% of empty fetch. That is
not the live instruction mix. Paired FTRV is already present in signed J8G.
Generic fetch or one-cycle scalar changes are lower priority.

## 2. Holly raster

**First question.** Improve sustained opaque resolve throughput, starting at
the perspective and bilinear sampling path. In both `6d03a7729` scenes, an
opaque fragment waited with sampler-ready low and room left in the position
queue for 13.12–13.40 ms. Internal sampler FETCH occupied 17.92–18.08 ms
while positions were pending. These windows can overlap and are not savings
estimates. Next look at visibility depth division and row bounds, which
occupied 11.08–11.33 ms of triangle clocks in those scenes.

**First handoff.** On the same two scenes, split blocked resolve into full
perspective work, internal fetch and output retirement. A/B one change to
the sustained acceptance rate. Report BEGIN-to-DONE clocks and the affected
hold, with byte-identical complete RGB565 frames and the same ordered scene
writes. Keep post-BEGIN triangle and sampler changes separate from TA ingress
and binner changes. [Holly renderer and replay guide](../../sources/misteross/cores/fes-common/rtl/holly/README.md)

## 3. TA acceptance and list walking

**First question.** SQ offer-without-ready appears in the middle of the
short native gap. Distinguish an SH-4 grant or acknowledgement delay from
TA FIFO admission, decoder drain and binner scene-port waits. Inside the
binner, separate object-pointer-block (OPB) reads from strip writes and list
setup. In the frozen `7e80f4d3` board replay, an opt-in OPB tail reuse
prototype shortened the next-START interval by 2.12 ms with 15 matching
outputs. That is an isolated win on the modeled AXI schedule, not an
explanation of the native gap or a reason to widen the FIFO.

**First handoff.** Deliver an event-to-cycle accounting for offered SQ
word, FIFO acceptance, decoder/binner handoff and owned scene response,
using the same frame IDs and gap boundaries as the SH-4 owner. Retain the
ordered TA stream, ordered writes and frame outputs in the replay. Advance
the OPB prototype separately only if the owned wait and exposed delta justify
it. Do not mix it into the raster lane.

## Join and decision

Join the previous writer ID, next applied START and next raster BEGIN in
one receipt. The exclusive CPU accounting must close at two 200 MHz CPU
slots per 100 MHz Holly tick. Concurrent TA and memory activity should be
reported as intersections, not added to CPU elapsed time. Record generated
VBlank, guest IRQ entry or acknowledgement and render-ready state separately
from observed polling. If waiting after readiness is material, move that
gate up the list. If it is not, spend the next performance pass on the
largest repeatable owned contributor.

The retained inputs are identified below so later work can select the same
cohorts without publishing game media or private captures.

- Signed J8G package `25ba9d8166e87052ba74b70fc32bf51949a46acad1cd959830d8acf9f2d5512f`,
  embedded build `8d9403f6f0ad247af0dc24be26ef137b`. Long `active-ta-profile.csv`
  SHA-256 `cfeb081ceb0adf46ae016aca3cf4e133fcdd3c567564408a917f1ea4a35d4cb2`.
- Short START-bracket trace SHA-256
  `1536012c73044153600b971e2d0abacef5a92e235dca603bd90158e07752e424`.
- Renderer baseline `6d03a7729774d0e65368f9ca98640a6a8df2a8a2`, scenes
  `turn-07300` and `turn-07301`. Reference Flycast source
  `a6d31a465173d3b787ad806bd44ffa8a05aa0847`.
