# Atari ST cycle timing, DE25 against DE10, 29 November 2026

Piece 2 of the Atari ST row in the DE25 tier 1 tracker
([#2329](https://github.com/DeanoC/fes/issues/2329)), and the ST half of
[#2042](https://github.com/DeanoC/fes/issues/2042). On the DE10 the ST's TOS
ROM sits in block RAM (`st_rom`). On the DE25 the producer puts it in board
SDRAM, beside the ST's RAM. This record measures whether the 68000 still sees
the same timing.

**Result.** It does not match. On Kit D25 a loop of ROM word reads runs 24.5%
slower than on the DE10, and TOS code (XBIOS `Random()`) 17.6% slower: each
ROM access costs about one more 4-cycle bus slot. Loops in RAM are 0.4% slower,
because TOS's VBL and 200 Hz timer handlers run from ROM. The machine clock and
the frame rate match. The DE10 itself matches Hatari 2.4.1 to within 0.02%,
except XBIOS calls (0.3% faster than Hatari). The fix is
tracked as [#2437](https://github.com/DeanoC/fes/issues/2437).

## Method

[`sttiming.s`](sttiming.s) is a 455-byte executable boot sector, written for
this record. [`build_sttiming_st.py`](build_sttiming_st.py) wraps it in a
single-sided 80×1×9 `.st` (368,640 bytes) with an empty FAT12 file system. TOS
runs it in supervisor mode with interrupts at IPL 3. It waits 2 s after boot,
then makes three passes of six tests and prints each count:

| Test | Loop body | Window |
| --- | --- | --- |
| `RAM` | 8 × `move.w (a0),d0` from RAM at `$20000` | 200 ticks of `_hz_200` (1 s) |
| `ROM` | the same, from the TOS ROM at `$FC0000` | 1 s |
| `REG` | `mulu`, 2 × `ror.l #8`: instruction fetch only | 1 s |
| `XBIOS` | XBIOS `Random()` through `trap #14`: TOS code running from ROM | 1 s |
| `FRAME` | the `REG` loop, over 50 VBLs (`_frclock`) | 50 frames |
| `VBL5S` | VBLs counted | 1000 ticks (5 s) |

Each loop also does `addq.l` and a `cmp.l` with the tick or frame counter, so
every count is iterations per window. A count therefore folds in the ST's bus
wait states, the cost of the timer and VBL interrupts, and (for `ROM` and
`XBIOS`) the ROM path. `FRAME` ties the CPU to the video clock, and `VBL5S`
ties the video clock to the MFP clock. The program never returns, so its
screen stays up for capture.

Assembled with GNU as 2.40 (`binutils-m68k-linux-gnu`, Debian 12):

```sh
m68k-linux-gnu-as -m68000 -o t.o sttiming.s
m68k-linux-gnu-objcopy -O binary t.o t.bin
python3 build_sttiming_st.py t.bin sttiming.st
```

| File | Bytes | SHA-256 |
| --- | --- | --- |
| `t.bin` | 455 | `fcf24e89e8aeb19a64a13ff4e225194d22297d0efa5b0367a80fb8fbe1b59159` |
| `sttiming.st` | 368,640 | `96b658fa09b6362cbf5423e0e9636ef3c1d350eab3fc6e9579b6df5eebb03be9` |

All three machines ran the same `.st` with user-supplied TOS 1.04 UK, the
firmware of the DE10 game corpus. No ROM bytes or hashes are recorded here.

## Results

Counts from the third pass. On the two kits, every count is within 4 of the
same test in the other passes; Hatari's `FRAME` varies by 9.

| Test | Hatari 2.4.1 | DE10, Kit A | DE25, Kit D25 |
| --- | --- | --- | --- |
| `RAM` | 78,778 | 78,774 | 78,460 (−0.40%) |
| `ROM` | 78,779 | 78,778 | 59,443 (−24.54%) |
| `REG` | 63,532 | 63,531 | 63,280 (−0.40%) |
| `XBIOS` | 6,248 | 6,267 | 5,165 (−17.58%) |
| `FRAME` | 63,473 | 63,463 | 63,213 (−0.39%) |
| `VBL5S` | 250 | 250 | 250 |

![Hatari](frames/hatari.png)
![DE10 Kit A](frames/de10-kita.png)
![DE25 Kit D25](frames/de25-d25.png)

Percentages are against the DE10.

- **ROM reads.** The `ROM` loop is about 100 cycles per iteration at the
  ST's 8 MHz bus timing (8 × 8 for the reads, 8 for `addq.l`, 18 for
  `cmp.l (xxx).w`, 10 for the taken `bhi`). 78,778 / 59,443 = 1.325, so on
  Kit D25 an iteration takes about 32 cycles more: about 4 more per ROM word
  read, one more 4-cycle ST bus slot. On the DE10, `st_rom` answers in five
  machine clocks. On the DE25 the ROM is in SDRAM and the read waits for the
  CPU's phase slot in `st_memory`, as a RAM read does
  ([board README](https://github.com/fes-system/fes-atari-st/blob/main/boards/de25nano/atari-st/README.md)).
- **TOS code.** `XBIOS` is the `trap #14` path and `Random()` in ROM, mostly
  instruction fetch from ROM, so it loses less than the pure data loop.
- **RAM and register loops.** Their code and data are in RAM, and they lose
  0.4%. The machine clocks are 52.222222 MHz on DE25 and 52.224 MHz on DE10,
  a 0.003% difference, and `VBL5S` is the same. What does differ is TOS's
  VBL and 200 Hz handlers, which run from ROM during every window. `FRAME`,
  which counts against the VBL instead of the timer, loses the same 0.4%.
- **What this means for games.** A game that runs from RAM with TOS's
  interrupts on gets 0.4% less CPU per frame; one that calls TOS (GEM
  programs, the Lurking Horror interpreter) runs those calls about 18%
  slower. Code that counts cycles in ROM is wrong by a bus slot per access.
  The four DE10 corpus games ran on Kit D25 in the same claim (their record
  is a separate PR), but the core is not cycle-equal to the DE10 until #2437
  is fixed.

## Runs

- **Hatari 2.4.1** (Debian `2.4.1+dfsg-2`) as in the
  [DE10 corpus record](../2026-11-07-atari-st-game-acceptance/summary.md#reference):
  520ST, 68000 at 8 MHz, 512 KiB, `--compatible on`, TOS 1.04, the screenshot
  75 s after boot.
- **DE10, Kit A, 29 November 00:24–00:35 EET.** Main's sealed ST package
  `2b54eb672a057cc13bdaa0af12dda30bae657772e3ae4ae465afa9deba8957b4`, the
  package of the [main-package corpus record](../2026-11-08-atari-st-main-package/summary.md).
  The DE10 ST RTL has not changed since that seal (only the shared Yosys lock
  moved, in #2161). A core-only run through a copy of HILQ's `hil-core.sh`
  (kind `core`, the shared host isolated to a run-local home): the package
  smoke passed 9/9, then the timing disk was imported, given a library entry
  with TOS 1.04 selected, and launched twice. Both launches gave the
  byte-identical frame `b24d4774…` at 60, 90 and 120 s. The runner restored
  the baseline (image `179affbb`, software `4c9c391e`, same boot ID, idle,
  lease free) and logged Kit A FREE.
- **DE25, Kit D25, 29 November 01:07–03:23 EET.** The exact-main package
  sealed for this work: main `e40c41731512a08fd66264c78bd3123b6be9e942`,
  Quartus Pro 26.3, model `520st`, package
  `aad66eedfb7069b690142570980cccc248525022a4e697983ca24b2f3e8f540d`
  (`.fcore` SHA-256
  `2f42ff77f8ba34c5cdd59362c0013ba2b6f986b5770622a6165075f6f46a8009`,
  BUILD_ID `f8bd385c7e52cce271fb6aea8ddb8f7c`, timing admitted). It ran in
  the game-acceptance claim through a copy of
  `scripts/powerboat/hil-de25-core.sh` with an operator hold added after the
  smoke: exact-head kit software `2892e4ef…` installed and activated, the
  package smoke and conformance passed, the timing disk ran as on the DE10,
  and its frame was the same at 60, 90 and 120 s (`060f92ab…`). The runner
  then reactivated the baseline bundle `cbf46803…`, `scripts/de25_restore.py`
  passed (same boot ID `7fe4f294…`) and MENU was seen on HDMI before it logged
  Kit D25 FREE. The next claim (03:32 EET, the corpus's run 2, same package and
  head) launched the disk again: its counts are within 3 of the first launch's
  on every test (third pass `RAM` 78,459, `ROM` 59,443), and its frame was
  again the same at 60, 90 and 120 s (`2f12142a…`).
- **Seal and timing on DE25 are not affected** by this record. It changes no
  RTL; [#2437](https://github.com/DeanoC/fes/issues/2437) tracks the change.

## Not covered

- Medium and high resolution, and the STE (out of scope, as in the DE10
  corpus).
- Cycle position within a bus slot (for example `move.l` against shifter
  contention): these loops only measure totals per second.
- The long board-SDRAM run waits on F6 (board SDRAM qualification) and is
  not part of this record.
