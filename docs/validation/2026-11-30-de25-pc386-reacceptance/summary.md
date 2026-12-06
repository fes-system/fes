# DE25 `fes.pc386` (`486sx`): re-acceptance of the exact-main 3f0965af package on Kit D25 (2026-11-30)

#2481 moved HDMI_TX_CLK to 180 degrees and made the ADV7513 hold timing a seal check, so it
changed every DE25 package. Kit acceptance follows the exact package bytes. This record reseals
the pc386 486SX at main `3f0965af` and reruns the Kit D25 smoke, conformance, the #2405
acceptance corpus and its `fes.persistence.words` round trip on the new package. It also counts
black frames for #2453. The support matrix's `kit-accepted` pc386 package moves from
`213e914b...` ([#2405 record](../2026-11-28-de25-pc386-kit-accepted/summary.md)) to the
package below.

## Package

| | |
| --- | --- |
| Package ID | `2d525ff3b895a9a3e14d423454733720cb8c7796c24b0e9ed416b842a9188b98` |
| `.fcore` SHA-256 | `644e2362d2246f68175366c14d3606de0de90af2ab8141a8e55d44ba95ed9ac0` |
| `core.rbf` SHA-256 | `ccc1520df340d83971aa02deb7080d99b2a280a74f456a3a09a482ba0f94d872` |
| BUILD_ID | `d77525e43665a3ed61230c102747e3e1` |
| Source | main `3f0965afa5a8b4b8900fcee31f2432c316982d00`, Quartus Pro 26.3 |
| Classification | `de25-pc386-package-candidate`, `package_timing_admission` true |

Main's `scripts/powerboat/de25-seal-auto.sh` sealed it unchanged from a private clone at the
exact head, under the Quartus Pro lease ([kit/pc386-reseal-seal.sh](kit/pc386-reseal-seal.sh)).
Every reported timing check passes and no rule is left unreviewed; nothing was relaxed.

| Clock | Worst setup slack | Worst hold slack |
| --- | --- | --- |
| `machine_pll_outclk0` (pc386 machine) | +0.011 ns | +0.001 ns |
| `video_clock` `iopll_0_outclk0` | +0.188 ns | 0.000 ns |
| `HDMI_TX_CLK` (ADV7513 Rev. B, #2481) | +0.904 ns | +6.140 ns |

The machine clock's setup margin is thin but closes.

## Kit D25 claims

Both claims used `scripts/powerboat/hil-de25-core.sh` at the same head with an operator hold
after the smoke ([kit/hil-pc386-reseal.diff](kit/hil-pc386-reseal.diff),
[kit/hil-pc386-reseal-a.diff](kit/hil-pc386-reseal-a.diff)). Each installed the exact-head kit
software bundle `d771dffe...` and passed the pc386 smoke (FreeDOS, in-lease relaunch, the
save kept over relaunch, DOOM E1M1 with audio). Each restored baseline bundle `cbf46803...`,
passed 21/21 restore checks with the boot ID unchanged, and showed MENU on HDMI
([restore-menu.png](frames/restore-menu.png)) before the ledger went FREE.

| Claim | In use | Free | Evidence (Powerboat) | Hold |
| --- | --- | --- | --- | --- |
| K1 | 05:25:46 | 06:09:33 | `/data/de25-pc386-reseal/K1-4` | conformance + #2405 corpus ([kit/pc386-reseal-hold.sh](kit/pc386-reseal-hold.sh)) |
| A1 | 06:34:34 | 06:50:51 | `/data/de25-pc386-reseal/A1-2` | #2405 Phase A + Serpent Isle recording ([kit/pc386-reseal-hold-a.sh](kit/pc386-reseal-hold-a.sh)) |

The corpus is #2405's harness, `run_corpus.py`, which lives on Powerboat and is not in the repo.
It ran from `/data/de25-pc386-reseal/run_corpus.py` with three hard-coded paths made
configurable ([kit/run_corpus.diff](kit/run_corpus.diff)).

## Conformance (K1)

`scripts/de25_conformance.py --core fes.pc386`: `PASS`, nothing pending.

- The FreeDOS ATA disk imports, is selected, and boots.
- `fesbeep`: 440.0 Hz held 2.1 s, `peak_rms=8142`
  ([conf-speaker-tone.png](frames/conf-speaker-tone.png)).
- `fesmouse` (#2430): `FESMOUSE READY`, then `MOUSE RIGHT DOWN` after the host mouse moves
  (`fes.mouse.relative`, [conf-mouse-moves-pointer.png](frames/conf-mouse-moves-pointer.png)).
- `md fesf3` changes the frame (delta 0.1016), the write is kept over Stop, and the relaunched
  session shows `C:\FESF3>` ([conf-write-kept.png](frames/conf-write-kept.png)).

## `fes.persistence.words` (A1)

Phase A of the #2405 runner, unchanged, driven by [kit/phase_a_only.py](kit/phase_a_only.py).
The runner is #2405's `run-kit-accepted.py`, byte-identical at `/data/de25-pc386-reseal/kitacc2405.py`
on Powerboat and, like the corpus harness, not in the repo:

- A new pc386 entry's settings start at revision `absent`. A PUT sets preset 3; a second PUT
  with the stale `absent` revision gets `409`.
- FreeDOS `date` reads `Mon 11-30-2026`, matching the UTC date
  ([phaseA-rtc.png](frames/phaseA-rtc.png)).
- `C:\PERSIST.TXT` written in generation 1 reads back `FESACC-PERSIST` after Stop and relaunch
  ([phaseA-ata-relaunch.png](frames/phaseA-ata-relaunch.png)). The kit's delta holds the
  17-byte file in 4 chunks.
- Preset 3 is kept over both Stops, and a PUT back to preset 0 round-trips.

## #2405 corpus (K1)

| Title | Result | Frames |
| --- | --- | --- |
| Windows for Workgroups 3.11 | Program Manager in 3.4 s; mouse maximise lands at `[208, 63]` on target `[204, 59]`; DOS window and Notepad saves read back from the ATA delta (10 chunks) | [program manager](frames/phaseC-program-manager.png), [mouse](frames/phaseC-mouse-maximized.png), [DOS](frames/phaseC-dos-type-note.png) |
| Ultima VII: Black Gate | Save and reload (`same_spot=0.6532`, `save_vs_reload=0.4477`, `static_roof=0.5673`), walk after reload `0.8891`, slot list names the save, `ULTIMA7/GAME00.U7` FLEX `fes2405bg` with 174 entries and 0 mismatches | [savepoint](frames/phaseB-u7bg-savepoint.png), [reloaded](frames/phaseB-u7bg-reloaded.png), [slots](frames/phaseB-u7bg-slots.png) |
| Ultima VII: Serpent Isle | Save and reload (`same_spot=0.1157`, `full_reload=0.1636`, avatar crop `0.0101`), slot list names the save, `SERPENT/GAME00.U7` FLEX `fes2405si` with 178 entries and 0 mismatches | [savepoint](frames/phaseB-u7si-savepoint.png), [reloaded](frames/phaseB-u7si-reloaded.png), [slots](frames/phaseB-u7si-slots.png) |
| Ultima VI | Save and relaunch diff `0.006`; 286-12 lute: 59 notes, key 6 median 840.41 Hz (27 notes; DE10 840.7 Hz), key 1 median 499.66 Hz (25 notes; DE10 499.78 Hz); DE10 waivers #1368, #1840, #1853, #2013 | [savepoint](frames/phaseB-u6-savepoint.png), [reloaded](frames/phaseB-u6-reloaded.png), [lute](frames/phaseB-u6-lute.png) |
| DOOM v1.9 | `F3` reload diff 0.0; E1M1 played to the tally, then moving in E1M2 (`0.3822`); `DOOM/DOOMSAV0.DSG` 25,350 B read back | [saved](frames/phaseB-doom-saved-view.png), [reloaded](frames/phaseB-doom-reloaded.png), [tally](frames/phaseB-doom-e1m1-tally.png), [E1M2](frames/phaseB-doom-e1m2.png) |
| Wolfenstein 3D | `F3` reload diff 0.0; E1L1 to the elevator and `FLOOR 1 COMPLETED`, then moving on floor 2 (`0.2635`); `WOLF3D/SAVEGAM0.WL6` 18,733 B read back | [saved](frames/phaseB-wolf3d-saved-view.png), [reloaded](frames/phaseB-wolf3d-reloaded.png), [tally](frames/phaseB-wolf3d-e1l1-tally.png), [floor 2](frames/phaseB-wolf3d-floor2.png) |

The harness runs the lute analyser at RMS threshold 200, where the notes merge into one. The
lute figures above re-run the same analyser on the same capture at threshold 1500, as #2405's
record did. The #2405 capture also gives one note at 200.

## Black frames (#2453)

A frame is black when its peak luma is 7 or below, the #2453 rule.
[kit/count_black.py](kit/count_black.py) measures it full range: each frame is scaled to
full-range grey first. Bare `signalstats` reads a black RGB still, or black in a TV-range
recording, as Y=16, which the rule would never count. The counter reads every full-size HDMI
still and every frame of every recording. A capture it cannot decode fails the count; none
failed.

| Capture | Frames | Black | Where |
| --- | --- | --- | --- |
| K1 stills (smoke, conformance, corpus) | 201 | 15 | 13 are the first boot poll, within 4 s of a launch, before the BIOS draws (`*-boot-01`, `freedos-01`, `freedos_relaunch-01`); 2 are Black Gate captures 3 s after clicking JOURNEY ONWARD (`b1-after-jo`, `b1-after-jo2`) |
| K1 Serpent Isle stills (part of the 201) | 33 | 2 | both first boot polls; 0 of the 31 in-play stills |
| A1 stills | 45 | 5 | all first boot polls |
| A1 Serpent Isle recording, 480 s in the world | 14,401 | 0 | |

The Serpent Isle recording starts once the opening dialogue is cleared. A1's hold log shows
`sirec rc=0` and a 480 s recording. As run, the hold returned only Phase A's status; the
committed [kit/pc386-reseal-hold-a.sh](kit/pc386-reseal-hold-a.sh) now fails on either. Water, sparkles, NPCs
and the pointer move throughout ([t=120 s](frames/sirec-t120.png),
[t=300 s](frames/sirec-t300.png), [t=470 s](frames/sirec-t470.png)), but the Avatar mostly
stays by the ship, so this is in-world play with little walking.

No black frame appears during play on this package. Every black still is a launch-time poll,
or a Black Gate capture after the menu click, where Serpent Isle's equivalent capture is not
black. The second case is consistent with the game's own fade, but nothing here proves that.
This covers 8 minutes of recording, not the length of play in which #2453 was seen.

## Out of scope

The `486dx` model (#2264, #2263).
