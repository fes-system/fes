# Lost Orbit (TR-DOS) on the Pentagon core, Kit B, 14 December 2026

This record adds **Lost Orbit** (Syndrome, 2026; Russian TR-DOS release) to the
Spectrum game acceptance evidence of
[2026-11-08-spectrum-game-acceptance](../2026-11-08-spectrum-game-acceptance/summary.md).
It follows that record's method on the same kit type (DE10-Nano, Kit B) and the
same Pentagon profile (`fes.pentagon`, Beta 128 TR-DOS). It is one title on one
kit, not a rerun of the C1–C5 matrix, and it does not change the C1 result
recorded there.

**Result.** Lost Orbit boots from its `.trd` through TR-DOS and plays on both
keyboard and Kempston. Each control scheme has more than 10 minutes of looped
play with the character moving through rooms, jumping, firing, losing lives and
restarting. Stop followed by a relaunch cold-boots through TR-DOS to the title
again.

| Run | Controls | Play | Verdict |
| --- | --- | --- | --- |
| `lo-kbd-a` | keyboard, redefined to O P Q A Space | 630 s loop; blind keys later opened the game's key-definition screen, so under 10 min stayed in gameplay | not counted (driver) |
| `lo-kbd-b` | keyboard, redefined to O P Q A Space | 660 s loop, gameplay throughout the 15 s grabs | **pass** |
| `lo-kemp` | Kempston (controller 0), menu shows `KEMPSTON ВКЛ` | 620 s loop plus a 20 s cadence window, gameplay throughout | **pass** |

## Package, firmware and media

The run used the published stable DE10 Pentagon package, not a fresh seal.

| Item | Value |
| --- | --- |
| Package | `fes.pentagon` 0.5.0, built from `14c39545a8ec97c27f6e66232048b4136dc2b1ed` |
| Package ID | `2d72fff661865ef635930b6b333c08082731b6df4c0eae462f82fe6bf5afc6a4` |
| `.fcore` SHA-256 | `77c66f8a964f7e6bf5a5880cda191b83df3dfb66fc056c075d03185ce4a9e819` |
| Payload `core.rbf` SHA-256 | `7be06030e0c2560d9019334f8a6a2623ba994ece451c476e50d7e122e19e4fbc` (3,062,257 bytes) |
| Build ID | `c5235b3a9db5d0b74db2efdd0141f17d` |
| Firmware `pentagon-firmware` (49,152 bytes) | `3ef7872a0769ddf55a207b0178277fbb39d446169886c1c2f7a8b5d662b5f16f` |
| Media `lost_ru.trd` (655,360 bytes) | `cb579c828a9b381db3ce1a643be0fad07c0de7f4379c76116897ec951d151a68` |

The media came from
[zxart.ee release file 607079](https://zxart.ee/releasefile/id:607079/lost_ru.trd).
Firmware and media are private copies used on Powerboat and the kit only.
Nothing copyrighted is committed: no ROM, media or frame. The record keeps
hashes and measurements.

## Method

**Kit path.** Kit B ran core-only on its baseline: image good `145ad0da`,
software `f4b41bc5`, launcher `5d4ee551`, FAT idle `64f1f16d`, boot ID
`546dcb6f-1717-4fd4-be5a-77d6c51523ea`. Nothing was installed on the kit's
image, the image wasn't changed and the kit wasn't rebooted. No flash, JTAG or
QSPI write was made.

The run used the kit-HIL wrapper's claim, isolation and restore path. A private
FogCast host (promoted host `d99615eb`, private state) targeted Kit B only and
ran the normal library flow:

- Install the package and link the firmware.
- Install the media and create the library game
  `fpga-lost-orbit-syndrome-2026-tr-dos-f0cf2a303f86`.
- Launch, then send keyboard and pad input through
  `/api/v1/session/input/event`.
- Stop, then relaunch the same library game.

Controller 0 is the core's built-in Kempston port, as in the 8 November record.

The game and its controls were not known in advance, so the load and menu path
was driven interactively from the captured frames, and the play loops used a
fixed step pattern.

**Capture.** Frames and video came from Kit B's HDMI capture on Powerboat
(`fes-4kpro-hil`), 1920×1080. Cadence windows are 20 s at 60 fps, stored as
480×270 grey. Audio is the captured HDMI audio, reduced to per-second RMS.

**Reference.** No Fuse reference was run for this title. No Fuse build with a
Pentagon model was available on Powerboat, so there is no cell comparison
against an emulator. The verdict rests on the kit evidence below.

## Load and menu

1. **Launch.** The library game launched in 29.4 s (09:05:14–09:05:44 EET).
2. **TR-DOS boot.** The disk autoboots. The title screen "Lost Orbit" with the
   astronaut, base and "НАЖМИ ЛЮБУЮ КЛАВИШУ" (press any key) was showing by
   about 20 s after launch and was unchanged at 35 s.
3. **Intro and menu.** Space starts the intro sequence. Enter leads to the main
   menu: 1 start game, 2 controls, 3 instructions, 4 music, 5 Kempston.
4. **Controls.** Option 2 opens the key-definition screen. The keys were set to
   O left, P right, Q jump, A crouch, Space fire, M map, N music. The screen
   notes that keys 6 7 8 9 0 always work as Sinclair joystick.
5. **Start.** Option 1 shows two instruction pages ("МИР", "ЧУЖИЕ"), each
   dismissed with a key, then returns to the menu. Pressing 1 again starts the
   game at the landed ship, with the status bar showing lives, energy and the
   fuel-cell counter `00/30`. Gameplay began at 09:10:38 EET.

## Keyboard play

**Input probe.** Holding P walked the astronaut right into the next room.
Space fired and Q jumped; the frames show the astronaut in the air and the
rooms changing.

**Cadence.** The 20 s 60 fps window during keyboard play had 1200 frames,
54.6 updates/s, a longest still run of 12 frames and no black frames
(SHA-256 `87c925cf…`).

**`lo-kbd-a`.** A 630 s loop (09:15:14–09:25:44 EET) of P, Q, Space, O and A,
with a grab every 15 s, made 1204 presses. The early grabs show gameplay in
several rooms. Later, blind presses reached the menu and opened the
key-definition screen, which redefined the keys. This run is not counted.

**`lo-kbd-b`.** The keys were redefined again to O P Q A Space M N. A 660 s
loop (09:28:09–09:39:09 EET) used the same pattern with a "1" press after each
step, so a return to the menu would start the game again. It made 1646 presses
and took 44 grabs, all distinct. Every grab shows gameplay: the ship room, the
cave rooms, enemies, and respawns at the ship. The fuel-cell counter stayed
`00/30` in the retained grabs, so no fuel-cell pickup is documented.

**Audio.** HDMI audio was above the floor in every second of both loops
(median RMS about 1770–1780).

## Kempston play

After the cold relaunch, the menu showed `5 KEMPSTON ВКЛ` (on).

**Probe.** With the game started by "1", controller 0 right walked the
astronaut right into the cave rooms, up jumped, and fire shot. The frames show
the astronaut moving across rooms and respawning at the ship.

**`lo-kemp`.** A 620 s loop (09:47:05–09:57:25 EET) of right, left, up, down
and fire on controller 0, with a "1" press after each step, made 1470 presses
and took 42 grabs, all distinct. Every grab shows gameplay in the ship room
and cave rooms, with enemies and respawns.

**Cadence.** A further 20 s 60 fps window with Kempston input
(09:58:24–09:58:48 EET) had 1200 frames, 56.1 updates/s, a longest still run
of 4 frames and no black frames (SHA-256 `1f7f6f53…`).

**Audio.** HDMI audio was above the floor in every second of the loop
(median RMS 1774).

## Stop and relaunch

- **First Stop** (09:40:03 EET) returned to the kit menu.
- **First relaunch** (09:40:37 EET) started the session with the disk unit
  ready, and the audio played the load and then the title music. The capture,
  though, stayed black for about 3 minutes, and Space, Enter and 1 did not
  change it.
- **Second Stop** (09:43:55 EET) returned to the kit menu again, with the
  picture normal.
- **Second relaunch** (09:44:30 EET) cold-booted normally: TR-DOS 5.03, the
  Lost Orbit title, "press any key", and the menu. The cold boot was recorded
  as a 75 s video.

The cause of the black capture after the first relaunch is not known. It was
not investigated further, because the next cold boot was clean.

## Kit housekeeping

- **Claim.** Kit B was claimed at 09:03:43 EET, after waiting for earlier kit
  jobs to release it.
- **Release.** The driver stopped the session and exited at 09:59:06 EET. The
  wrapper restored the baseline and reported `HIL_VERDICT PASS`: image good
  `145ad0da`, same boot ID (no reboot), software `f4b41bc5` selected and
  active, no pending, idle `64f1f16d`, launcher `5d4ee551`, shared host
  `d99615eb`. No promote.
- **Free.** Kit B was marked FREE with the baseline restored at 10:00 EET.
- **Kept on Powerboat.** Frames, captures, audio, the command and ack logs and
  the wrapper logs are in `~/bob-jobs/lost-orbit-20261214/runs/lo2-a1`.
