<!-- SPDX-License-Identifier: GPL-2.0-or-later -->

# PC Engine CD interface

[`pce_cd`](rtl/pce_cd.sv) implements the console registers, a logical
drive, a 2 KiB sector buffer and a stereo mixer. [`pce_adpcm`](rtl/pce_adpcm.sv)
provides the 64 KiB sample RAM, CPU and DMA ports, and the 4-bit differential
decoder. Both use a single rising-edge clock and active-high synchronous
reset. Supply `ce` at 21.47727 MHz for drive pacing, DMA and audio. The CPU
and media interfaces can transfer on every `clk`, independently of `ce`.

## Loading a disc

After reset, pulse `toc_we` for one clock per table entry. All port values
are binary. Write track 0 first with `toc_lba` equal to the first sector
past the end of the disc. This also ejects any previous disc and cancels
pending transfers. Write tracks 1 through N in increasing order, up to 99.
Supply the index-1 start LBA on `toc_lba` and set `toc_data` for data tracks.
Start the first track at LBA 0. Deposit the entire table before issuing
commands. Without track 1 the drive reports no medium.

For a single-track ISO of N sectors, write track 0 with LBA N and then
track 1 with LBA 0 and `toc_data=1`. The [ISO bridge](rtl/pce_iso.sv)
provides this configuration. Assert both resets at startup. Use just
`reset` for soft resets so outstanding host reads finish safely. Keep
each host ACK high for all 256 ordered halfword writes. The bridge
discards a cancelled read and retries a short or malformed block.
Mixed-mode discs require a host that supplies the full table and the audio bytes.

When `request` is asserted, use the stable `lba` and `audio_sector` to select
the payload. Each rising clock with both `sector_valid` and `sector_ready`
transfers one byte on `sector_data`. Hold a pending valid byte until accepted
or cancelled. If `request` drops before completion, discard any unused bytes.
A subsequent request starts again at byte 0, even for the same LBA.

| `audio_sector` | Payload | Flow control |
| --- | --- | --- |
| 0 | 2,048 user bytes, without header or ECC | The CPU sees the sector only after the last byte arrives. Consecutive sectors of a READ are exposed at least 286,364 master ticks apart. |
| 1 | 588 stereo frames, 2,352 bytes in total | Send left low, left high, right low, right high as signed 16-bit little-endian PCM. The drive consumes a frame at 44.1 kHz and backpressures the source between frames. |

The audio path holds the last sample on underrun. A data track encountered
during audio playback advances silently. A data read on an audio track
returns a check condition. Reading the next sector never requires the host
to guess the CPU transfer rate.

## CPU interface

Pulse `sel` for one clock per transaction. Drive `addr` relative to physical
address `$1FF800`. Read `rdata` combinationally before the rising edge or
assert `we` with `wdata` to write. The addresses below use bank $FF offsets.
The surrounding console owns the System Card ROM, work RAM, CD RAM,
Super System RAM and backup RAM.

To read one sector at LBA 7, follow this sequence.

1. Write $81 to $1800. Wait for `($1800 & $F8) == $D0`.
2. Send six bytes `08 00 00 07 01 00`. Write each to $1801, set ACK
   ($1802 bit 7), wait for REQ ($1800 bit 6) to clear, then clear ACK.
   Preserve interrupt enables in the low bits of $1802. Wait for REQ
   before each new byte.
3. Poll $1800 masked by $F8. At $C8, read 2,048 bytes from $1808.
   Alternatively read each byte from $1801 and pulse ACK manually.
   At $D8 the drive has entered status, including on an error.
4. Read $1801 at $D8 and pulse ACK. A status of $00 means success,
   $02 means check condition. At $F8 read the completion message $00
   and pulse ACK once more. The bus returns to idle.

| Command | Model |
| --- | --- |
| $00, $03 | TEST UNIT READY and REQUEST SENSE. The latter returns up to 18 bytes, limited by byte 4. |
| $08 | READ(6) takes a 21-bit LBA from bytes 1–3 and a sector count from byte 4. Zero selects 256 sectors. |
| $D8, $D9 | Cue/start and end control. Byte 9 bits 7–6 select binary LBA in bytes 3–5, BCD minute/second/frame in bytes 2–4, or BCD track in byte 2. Absolute time includes a 150-frame offset. A zero mode in byte 1 cues $D8. The $D9 modes 0–3 stop, loop, signal completion or play once. |
| $DA, $DD | Pause and synthesized ten-byte subchannel Q response with status, track type, track, index 1 and relative and absolute times. |
| $DE | Directory modes 0–2 return the first/last tracks, lead-out time, or track time and type. Track $AA selects lead-out. |

The active-high `irq` uses the enabled bits of $1803. Bit 6 signals data
ready, bit 5 transfer or audio completion, bit 3 sample end and bit 2 sample
buffer at or below 32 KiB during playback. Reading $1803 also locks backup
RAM and toggles the channel selected for the PCM meter. Write $1805 to
capture that channel and read $1805/$1806 for the signed sample. Write
$1807 with bit 7 set to unlock the 2 KiB backup RAM through `bram_enable`.
Pulse bit 1 of $1804 to abort a command and reset the drive. The track
table survives this bus reset. The `SUPER_CD` parameter enables the identification
bytes in the $18C0 area. The `usa` input selects the US values at $18C5
and $18C6 when high and the Japanese values when low.

## ADPCM and audio

Write $1808/$1809 to latch a 16-bit value. Pulse $180D with $03 to load
the write pointer, $0C to load the read pointer or $10 to load the byte
count. Return the control bits to zero between loads. The model uses
$02 and $08 for the corresponding pointer minus one. The pointers wrap
independently. A count of zero selects 65,536 bytes.

Use $180A for sample RAM. Discard the first read after a pointer change.
$180C bits 7 and 2 report read and write busy. Set either low bit of $180B
during a READ to route data into ADPCM RAM. The controller clears those
bits on completion. DMA and playback can run together.

Set $180E bits 3–0 to choose a rate of `32000 / (16 - value)` samples/s.
Set $180D bit 5 to start high-nibble-first playback and bit 6 for automatic
stop at the end of the byte count. $180C bit 3 reports playing. Pulse $180D
bit 7 to reset the controller while preserving sample RAM. The output mixes
this mono stream with stereo CD audio using signed saturation. $180F bit 3
enables a linear fade. Bit 2 selects the duration (0 for approximately
eight seconds, 1 for two) and bit 1 selects the source (0 for CD audio,
1 for ADPCM).

## Fidelity and references

[The bus test](sim/cd_test.cpp) uses synthetic sectors and samples. It
checks command pacing, DMA, ring wrap, decoder values and saturation,
track changes, loop and pause behavior, fading and interrupt delivery.
It does not establish System Card compatibility, game compatibility,
analog fidelity or operation on physical hardware.

The model omits mechanical seek delays, damaged-media recovery, index-0
pregaps, raw subcode, subcode interrupts and exact analog filtering.
Pausing and resuming repeats the current sector. Control-bit edge cases,
ADPCM read/write delays and interrupt thresholds, and meter and fader
timing still need hardware comparison.

This is original RTL. Behavioral references include Charles MacDonald's
[PC Engine technical notes, section 8](https://raw.githubusercontent.com/asterick/TurboSharp/master/Text/pcetech.txt),
the [System Card call reference](https://www.zeograd.com/download/pce_bios.html),
the [pcemu hardware documentation](https://emuforge.org/emulators/pcemu/docs/hw/cdrom/)
and the [MAME CD device model](https://github.com/mamedev/mame/blob/master/src/mame/nec/pce_cd.cpp)
by Wilbert Pol and Angelo Salese (BSD-3-Clause). No external emulator
source, System Card firmware or disc content is included in these modules.
