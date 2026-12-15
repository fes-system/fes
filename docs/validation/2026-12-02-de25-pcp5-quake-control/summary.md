# Quake 1.06 on the DE25 486DX control

Two independent managed Kit D25 runs measured **11.6 FPS with game sound** and **12.0 FPS with sound disabled**. Both completed all 969 frames of DOS Quake 1.06 `demo1` at 320×200. The control is the sealed, 111.904762 MHz [486DX seed-2 package](https://github.com/DeanoC/fes/pull/2547) from head `3dd77a8461`. Moving from 83.7 to 48.45 seconds requires about 1.73 times the measured audible throughput.

| Arm | Runs | Guest elapsed | Sound evidence | Guest clock / host monotonic, repeat |
| --- | ---: | ---: | --- | --- |
| Sound on | 2 | 83.7 s each | Sound Blaster 2, DMA 1, 8-bit mono at 11,025 Hz. HDMI audio exceeded RMS 450 in all 105 and 99 sampled 100 ms windows. | 146 s / 145.418 s |
| Sound off | 2 | 80.8 s each | Zero qualifying HDMI audio windows in either run. | 133 s / 132.195 s |

Each arm used its own fresh managed ATA entry. Both arms ran `quake -condebug -nocdaudio +exec mode0.cfg +timedemo demo1`, with `-nosound` added for the muted arm. HDMI captures show the demo and completion. After the timedemo the driver queried the video mode, quit to FreeDOS, stopped the session, and recovered the score from the saved guest disk. It also queried `soundinfo` on the audible arm. The second run compared the DOS clock before launch and after exit with elapsed time on Powerboat. DOS clock samples are truncated to whole seconds. Runs from now on pass `-nojoy` because the pc386 gameport (#381) triggers Quake's joystick calibration prompt.

Kit J8G passed all 21 baseline restore checks after **each** claim. The [receipts](runs.json) identify each run, original EXE, PAK, demo, settings, immutable disk, package, captured audio, guest log and restore report by digest. These are measurements of the 486DX reference for `fes.pcp5` development.

## Candidate performance gate

The two successful 486DX controls above used the command-line timedemo. The repeat calibrated the guest clock across the entire launch and exit. For the candidate, the driver first waits for an active local map and a marker at the start of a Quake console line. From that console it submits `toggleconsole;timedemo demo1`. Powerboat measures from immediately before sending Enter until the fresh HDMI capture that shows completion. This is a conservative upper bound on the demo interval. It includes input delivery, initial loading and capture latency. A near-threshold score may need closer external timing to establish acceptance.

The normal managed `fes.pcp5` path runs one fresh muted comparison and two fresh sound-on sessions. Each audible run must complete all 969 frames at 320×200, report at least 20.0 FPS with a guest elapsed time whose rounding interval fits the 48.45 s limit, and finish inside the external 48.45 s bound. The driver checks the hardware sound device in the guest log, audible HDMI windows, renderer movement and the independent DOS clock. It reads each score back from the stopped session’s saved disk.

For a one-on/one-off diagnostic, use `scripts/de25_pc386_smoke.py --quake-pair` within a separately claimed and restored D25 session. On a 486DX, `--console-timing` selects the console-to-score path. A completed measurement exits 3 and records `measurement_completed: true` with `pass: false`. The exact-head HIL runner rejects measurement environment flags before taking the kit claim. Only the normal three-session PCP5 run can satisfy the acceptance gate.

Two J8G diagnostics exposed problems with the first console-timing driver. One accepted the echoed DOS command as a ready marker. The next started the demo with the Quake console still drawn over gameplay. The movement check stopped both runs, and all 21 restoration checks passed after each. The corrected command closed the console and completed `demo1` with visible gameplay in local QEMU. Its saved console log bound the exact keyboard command to 969 frames and the post-run 320×200 report. The corrected sequence still needs a physical candidate run. The [timing-driver receipt](timing-driver.json) records the failed checks, restores and host-only control separately.
