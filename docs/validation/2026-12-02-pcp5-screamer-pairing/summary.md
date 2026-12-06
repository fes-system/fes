# DOS Screamer race pair replay

The PCP5 U/V RTL retired **7,517 pairs** in three samples from an original Screamer race, with both instructions checked against a level-5 Bochs reference. Every two-instruction retirement offered by the RTL in these windows passed the comparison. The samples include the 14, 12 and 9 second HUD displays and cover 49,152 instruction positions plus two look-ahead records per window.

| Race HUD | Instruction offset after HUD | Verified pairs | Distinct PC pairs | V uses U flags | Register or control | With load | With store |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 14 | 0 | 1,127 | 273 | 555 | 542 | 505 | 80 |
| 12 | 50,000 | 3,133 | 98 | 1,670 | 1,531 | 1,332 | 270 |
| 9 | 100,000 | 3,257 | 73 | 1,780 | 1,599 | 1,385 | 273 |

The capture boots the pinned retail disk in QEMU, takes a private copy for the auto-start batch line, checks five menu/load screens in order and holds the accelerator from the load screen. The plugin recognizes completed 320×200 guest VGA blits and the in-race 15→14→13→12→11→10→9 HUD sequence before accepting the samples. The [receipt](receipt.json) records the precise disk, firmware, host binary, images, RTL, oracle, trace and replay digests. Raw game bytes, guest register and memory records and screenshots are retained at the private run directory in that receipt.

The replay initializes each candidate from the observed guest registers, feeds the original instruction bytes to the U/V RTL, supplies the observed data for a single ready, fault-free access and checks retirement PCs, final registers, next PC and memory address, width, direction and data. Bochs steps both instructions and checks each against the corresponding QEMU guest state. Incoming QEMU arithmetic flags can be stale even with one instruction per translation block. The replay therefore discards pairs that need unknown incoming flags. For the others it runs both a clear and a set incoming arithmetic flag pattern, checks every architecturally defined output flag against Bochs, and admits a dependent branch only when U defines the flags it consumes. Corrupting the countdown and the recorded store values caused the expected failures.

These counts measure successful isolated U/V retirements under the sampled guest dependencies. Each window skips unsupported groups and resumes from observed state. Fetch stalls, protection faults, multi-access execution, x87 and execution of the complete race on the new CPU require separate integrated measurements. Input timing can shift the precise instruction mix in a fresh capture.

## Reproduction

Provide the private retail fixture, its five pinned visual templates and the QEMU 10 plugin-capable system binary, firmware and header from the fixture tools. Install mtools, GLib development files, a C/C++ compiler and Verilator. The replay uses the same pre-MMX level-5 Bochs build and cache as the PCP5 oracle. From the FES root, use a fresh private output directory.

```sh
SIM=sources/misteross/cores/fes-pcp5/sim
SYSROOT="$SCREAMER/tools/sysroot/usr"
mkdir -p "$RUN"
python3 "$SIM/screamer_trace.py" \
  --disk "$SCREAMER/media/retail.img" --templates "$SCREAMER/base/templates" \
  --qemu "$SYSROOT/bin/qemu-system-i386" --bios "$SYSROOT/share/seabios/bios.bin" \
  --vgabios "$SYSROOT/share/seabios/vgabios-stdvga.bin" \
  --header-dir "$SCREAMER/tools" --out "$RUN/run"
python3 "$SIM/screamer_replay.py" --negative-controls \
  --out "$RUN/replay" "$RUN/run/instructions.txt"
```

The capture driver writes its complete emulator command to `run/command.json`. Its emulator uses `-cpu pentium -m 16 -accel tcg,one-insn-per-tb=on -icount shift=5,sleep=off`. With larger translation blocks the debugger can expose a stale instruction pointer inside the block. The replay checks that each guest EIP matches the corresponding sampled instruction PC.
