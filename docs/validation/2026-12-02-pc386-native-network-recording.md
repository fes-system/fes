# pc386 native network recording on DE10

This is a hardware diagnostic with Wolfenstein 3D at 320×400 on Kit B. The
capture reads the FPGA's native VGA slots and PCM ring. The FPGA keeps its
local HDMI presenter and mixer. The host receives unscaled pixels over the
private gigabit LAN, then encodes the recording with FFV1 and 48 kHz mono PCM.

## Kit B result

The 60-second run on `6b9908e5d546261adc120cd9d5ac909f5b1822dd` sent and
recorded **4,206 consecutive source frames at 70.0863029 Hz** with no gaps,
duplicate insertions, queue drops, token failures or video CRC mismatches.
The first and last source sequences were 13,053 and 17,258. Their timestamp
span was 59.997457780 s. Every timestamp was within `968/1007` of an FPGA
clock tick from the expected fixed cadence.

The host received 2,159,620,840 TCP payload bytes, including 11,252
consecutive, on-clock PCM blocks. The Matroska file decoded to 4,206 FFV1
frames and 2,880,563 mono PCM samples at 48 kHz. Decoded PCM peak was 24,286.
There were 183 leading silence samples for alignment and no trailing or
interior padding. An independent decode matched every packed pixel byte and
every aligned PCM sample against the raw TCP stream. Physical HDMI showed
active graphics during the recording.
The fabric's `frames_shown` increased by 5,838 across the test bracket with
zero increases in scanout, presenter or plane underflows or FPGA capture
drops. The HDMI bitstream was unchanged.

The reader used `--persistent-video cached --strict --audio --seconds 60
--split-cpus 1 0 --capture-rt --video-size 320 400 --queue-frames 64` with
`nice -n -5`. Capture ran on HPS CPU 1. The sender and the Ethernet interrupt
ran on CPU 0. The video queue peaked at 41 of 64 frames and the PCM queue at
108 of 256 blocks. Mean row invalidation and copy took 1.46 ms each. Mean
video send wall time was 11.54 ms, peaking at 78.20 ms. The host spooled the
wire stream before encoding so the codec could not backpressure acquisition.

This qualifies the measured one-minute 320×400 diagnostic run on a private
gigabit LAN. It does not qualify higher VGA modes, other links or on-HPS
encoding.

The source clock is 61.44 MHz. At this VGA timing, one frame takes
`882769920/1007` ticks on average, or `125875/1796` frames per second
(70.0863029 Hz). Integer 70 fps would periodically discard a valid frame.
The recorder checks the consecutive source sequence and every timestamp
against the rational cadence and saves each source frame once. PCM block
sequences are consecutive and the 256-sample interval is exactly 327,680
ticks. Silence padding is bounded to the clip edges and measured separately.

## Throughput experiments

The [earlier pipe relay](2026-12-02-pc386-native-capture-throughput.md) sent
62.49 fps and missed 341 publications in 45 seconds. The following attempts
use the same sealed FPGA artifact. Wall-clock rates below include queue
startup and flush. They are distinct from the VGA clock above.

| Configuration | Observation | Remaining constraint |
| --- | --- | --- |
| Persistent Normal Non-cacheable, direct sender and live host encoder | 63.21 fps and 52 sequence gaps in the 8 s diagnostic | Mean DDR copy and token check 7.41 ms |
| Persistent cached, direct sender and live host encoder | 68.36 fps and 11 sequence gaps in the 8 s diagnostic | Mean row invalidation 1.94 ms, copy 1.83 ms and send 9.09 ms. The strict run filled its 8-frame queue. |
| Separate HPS CPUs, 16-frame queue and host raw spool before encoding | No send-queue loss in the 8 s diagnostic | The strict run sent 222 consecutive frames before an acquisition gap. Mean HPS video CRC 3.26 ms. |
| FPGA video CRC checked at the host instead of on the HPS | All 562 video frames covered by the 8 s diagnostic arrived without a source gap. | The strict prefix carried 794 checked frames and no source gap before the 16-frame send queue filled. |
| Vectored writes and 64 queue slots sized for 320×400 | All frames in the 8 s diagnostic arrived without a source gap. | The strict run missed one source frame after 182 transmissions even though the queue peaked at just two frames. |
| Lowest real-time round-robin priority on the acquisition CPU | The strict prefix carried 637 checksum-verified frames and continuous PCM. | One source gap and a 17.06 ms maximum idle sleep against a requested 0.5 ms. The queue peaked at three frames and never overflowed. |

The cached payload mappings are read-only and disjoint from the noncached
publication token pages. The reader invalidates the active rows before each
copy and checks the token after it. With direct TCP, the FPGA's expected CRC32
travels with each frame and the host checks it before encoding. The reader
does not need to traverse each frame a second time on the HPS. The independent
sender owns already copied frames and PCM until transmission completes.

The FPGA slots are also used by the local presenter. They are not a
three-frame history. The writer can alternate two slots, leaving a published
frame available for only about 15.8 ms in this mode. The larger sender queue
protects copies already in HPS memory. It cannot recover an overwritten FPGA
slot. To avoid sleeping across a publication, the pinned acquisition thread
sleeps early and polls in a window 6–19 ms after the preceding acquisition.
This changes no global scheduling or interrupt settings.

## Fixed artifact identities

- FPGA package `c7a771ba32cc08b32c4a77da36cc922b59b536c1f7ad89a623ba2d344542357e`.
- FPGA RBF SHA-256 `54a53004dcf8fe1c1149fd2e82dc4e07c5209c127ecd0dacc6790534c1daf616`.
- Managed software bundle `6b47389a283a3aca43dffbe2d60c9a52c6cd129f537a67987e740d3a8ba31246`, built from `b9283f6825`.
- Loaded driver `c57cf9c51e5af9df`, SHA-256 `5db50a808fb0f8d49f1414ce01b79c661b5ee6200d5477ad990019a687967368`, built for `5.15.1-MiSTer` at `d7adb20b4ca595838289406c083fff78f004a8c3`.
- Kit baseline image `179affbbd949d38652742a35735acf5cc9754043ab70157aa51b6cc6a1eed018` and baseline software `30e7be328a7f70f2e17b0f8b4a2b3b0743a90865c3df14dbd5a4d4efab88e56d`.
- ARM reader SHA-256 `673cd9c85e500ff8175bf14f32131d7b6c35fa7573c559f1b5dbd05395994e53`.
- One-minute wire SHA-256 `d18721dd09a29bf973179a8daaf79f212b192bd579a563efd252c3681ba726e1`.
- Matroska SHA-256 `4a97fb87868c9d5561e6026f81329d6e18101015e9294502cb983266a05b05b4`.

Before each capture, an ARM on-board probe passed 45 checks, including mapping
and invalidation, rejected writable mappings and write escalation, overlap
checks, and a `SIGBUS` on access after revocation. Each run checked physical
HDMI and zero increases in scanout, presenter and plane underflows and FPGA
capture drops. Failed recordings and their source/sender statistics remain
under `out/pc386-network-70/`.

The passing run is in `out/pc386-network-70/kit-b-6b9908e5d5-20261202T150924/`.
Its `session/` contains the wire audit, `ffprobe`, byte-for-byte decode
comparison, native stream profile, physical HDMI grab, before/after FPGA
counters, and Matroska recording.

The 23 focused reader and recorder tests, driver ABI mirror test and 26 kit
software acceptance fixtures passed. `make check` passed on the code changes.
The broader `make test-changed` was not green during iteration. It loaded a
mix of old fixtures and newly edited capture code and also reported two kit
restore mock failures. Those suites passed in the focused rerun. Runtime unit,
incremental-build and version-build checks passed before a time cap, then the
remaining active-tree and hardware-support-truth checks passed separately.
