# pc386 native capture throughput on DE10

Kit B ran Wolfenstein 3D at 320×400 with the same sealed DE10 pc386 package
as the [first capture](2026-12-02-pc386-native-capture.md). At 70 Hz, its
packed BGRX stream needs 35.84 MB/s and a frame period of about 14.3 ms. The
FPGA drove HDMI throughout. The reader never holds a slot or signals flow
control to the FPGA.

## Acquisition

The table gives wall-clock frame rates and mean elapsed time per call. The
copy mean includes page faults and copies discarded after a changed token.
CRC time covers only copies that reach the checksum. Video transport was
disabled in every row.

| Reader | Span | Validated fps | Sequence gaps | Map | Copy and token | Revoke | CRC |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| Uncached, 75 fps polling cap, slicing-by-four CRC | 12 s | 64.16 | 71 | — | 6.55 ms | — | 4.58 ms |
| Cached, 75 fps polling cap, slicing-by-four CRC | 12 s | 64.28 | 69 | 0.18 ms | 2.88 ms | 4.04 ms | 4.93 ms |
| Uncached, source rate, slicing-by-eight CRC | 18 s | 68.03 | 37 | — | 6.67 ms | — | 3.83 ms |
| Cached, source rate, slicing-by-eight CRC | 60 s | 69.25 | 50 | 0.16 ms | 2.72 ms | 3.78 ms | 4.11 ms |
| Cached, source rate, `nice -n -5` | 18 s | 70.03 | 0 | 0.14 ms | 2.44 ms | 3.42 ms | 3.51 ms |

The last row acquired and validated 1,263 consecutive publications with zero
token or CRC failures. Acquisition at normal priority missed 50 publications
over the longer run. Each cached copy uses a read-only mapping from the
installed `fes-window` driver and revokes it to flush clean CPU cache lines.
The trailer pages remain uncached and disjoint from the pixel mapping.

## Transport

Raw BGRX over SSH spent 52–68 ms on average writing each
frame. The completed cached run delivered 175 source frames at 14.48 fps with
PCM. The uncached run hit an audio ring overrun. Requesting SSH compression
produced a completed uncached run at 13.69 fps. The cached run with compression
requested also hit an audio ring overrun.

A temporary raw TCP probe on the private kit LAN sent the same stream to the
same host encoder. Both readers used source-rate selection and `nice -n -5`.

| Reader | Span | Source fps | Sequence gaps | Mean video write |
| --- | ---: | ---: | ---: | ---: |
| Uncached | 18 s | 54.14 | 286 | 8.01 ms |
| Cached | 45 s | 56.58 | 606 | 7.12 ms |

The cached run delivered 2,547 frames and 8,441 contiguous PCM blocks. The
output file's 70 fps cadence repeats frames when the reader misses a source
sequence. The DDR copy and write both run in the reader, so their elapsed
times add within each frame interval.

A separate probe queued the reader's output in a 2 MiB pipe and moved it to
the socket with `splice()` from a second process. With cached reads it sent
2,814 validated source frames in 45 seconds, or 62.49 fps, and 8,444 contiguous
PCM blocks. It missed 341 publications. Mean time in the reader was 2.31 ms
for copy and token check, 3.56 ms for revoke, 3.13 ms for CRC, and 5.40 ms to
write a video record into the pipe. Uncached reads with the relay reached
55.79 fps in 18 seconds.

Video scanout, presenter and plane underflow counters and the FPGA capture-drop
counter stayed at zero during the profiles. Each session restored the image
and bundle named in the kit status file before releasing the kit. The kit
software baseline was promoted from `7121d09d` to `30e7be32` between the direct
TCP and relay runs. Both runs used the same OS image and sealed FPGA package.

## Evidence

- FPGA package ID `c7a771ba32cc08b32c4a77da36cc922b59b536c1f7ad89a623ba2d344542357e`.
- Initial profiling reader SHA-256 `f956cb5f95cb77ccf17acca14862a0358959352ba7f99bd97f060b3e59b1c92e`.
- Source-rate reader SHA-256 `640680d6f998a4612d4274799c703ab56eff754f4e787507dcb494bfab684d8b`.
- TCP test adapter SHA-256 `0420db34606fb0a2776549f041f3ad957fe4d1e4333450b7ab93f6795ab453ac`.
- TCP relay test adapter SHA-256 `2444527ffd5d21d194a9b61e55a5058e09ab738b3c5aaecd5290678b80e99353`.
- The [core guide](https://github.com/fes-system/fes-pc/blob/main/cores/fes-pc386/README.md#native-capture-on-de10)
  describes the capture and profiling switches.
