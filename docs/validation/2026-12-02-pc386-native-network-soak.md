# Sustained pc386 native LAN capture on DE10

This follows the [one-minute qualification](2026-12-02-pc386-native-network-recording.md)
on Kit B. Both soak attempts kept the same sealed DE10 pc386 FPGA artifact,
kernel, kit software bundle and ARM reader. The only reader change from the
one-minute result raised the diagnostic time limit to 1,800 seconds. FPGA
HDMI remained on its existing presenter and mixer. Raw 320×400 native video
and 48 kHz mono PCM went over the kit's gigabit LAN to a host file, with
encoding outside the hardware run.

## Direct receiver

The first long attempt stopped at 183.2 s of acquisition. It acquired 12,837
frames with no source gaps or token failures but sent only 12,774 before its
64-frame sender queue filled. The longest video send took 668.46 ms. An
independent audit of the preserved 6,558,961,864-byte prefix verified every
received video CRC and timestamp, as well as 34,172 consecutive PCM blocks.
Physical HDMI was active and the fabric never incremented a capture or
display error counter. The run's named Wolfenstein save was read back from
six verified ATA delta chunks.

The forced-stall step stopped the sender at queue depth 64, reported an
explicit recording failure and did not publish an MKV. HDMI captured output
during the throttle phase and the frame counter advanced by 319 without new
underflows or resets. The game was on its difficulty menu, so the movement
check did not pass. This was not a full forced-stall pass.

## Buffered host receiver

The second run split the host's socket reader from disk writes with a bounded
256 MiB spool. The two threads transferred **64,775,792,340 bytes** from the
socket to disk. The writer reported a 681.58 ms maximum write, while the
socket reader's longest receive gap was 99.84 ms. Host queue occupancy
peaked at 28 MiB, with no waits for free buffers. On the kit, the maximum
video send interval fell to 168.47 ms and its queue peaked at 61 of 64.
The in-game test also sampled the HUD and reloaded the named save more often,
so these runs are not a strict single-variable comparison.

The reader exited successfully after **126,155 consecutive video frames**
and **337,500 continuous PCM blocks**, with no video or audio queue loss,
token failures, source sequence gaps or sender error. The source PTS span was
1,799.980806348 seconds. The FPGA displayed 108,564 frames across the run
bracket without additional scanout, presenter or plane underflows or FPGA
capture drops. Six in-game HDMI checkpoints passed. The seventh showed
Wolfenstein's Sound options screen with a working cursor, but did not satisfy
the in-game HUD test. The combined harness returned FAIL and skipped stall
injection when it could not verify active gameplay at that same screen. The
transport measurement and the gameplay/stall gates are separate evidence.

After restore, an independent audit checked every one of the 126,155 FPGA
video CRCs, source sequences 12,302–138,456 and the exact VGA cadence. All
337,500 PCM blocks had consecutive sequence numbers and exact 327,680-tick
spacing. The wire SHA-256 is
`1ef111b7867d6b854d15a662626eef490f57442fdf8902cfe8afb70a604c367c`.
All 126,155 decoded FFV1 video frames and 86,399,764 mono PCM samples matched
the wire byte-for-byte, with no format-induced frames, no inserted duplicates
and no silence padding at either audio boundary. The 3,745,480,533-byte
Matroska file has SHA-256
`18f2b09c7d9106bdb539d371e7a7132cf37c67aadab210807e0e693dafc1f145`.

The 19,273-byte Wolfenstein save was read back and matched the run's distinct
label and six verified ATA delta chunks.

## Isolated forced-stall test

A fresh Kit B Wolfenstein session completed the visual gate independently
from the soak. It reached a 64-deep sender queue and one explicit strict
queue drop when the receiver stopped reading. Both sender and recorder
returned failure. No Matroska or success summary was published. All three
physical HDMI grabs had the gameplay HUD, with 95.49% and 98.22% picture
changes as the camera turned across the frames. One grab was made during
receiver backpressure. The fabric showed 529 more HDMI frames and no new
capture drops, HDMI underflows or CPU resets. The kit baseline restore was
verified. Evidence is under
`out/pc386-network-stall/kit-b-c236e0771d-20261202T162732/`.

## Artifact and restore identities

- Soak reader source `20170996b98385c3ba82ad3cc91ae67d3be677d0` and ARM binary SHA-256 `60e871c3072df48ff0a956fefa78b161a3de5e983cc2805d899c8f0d9ccfe1e4`.
- FPGA package `c7a771ba32cc08b32c4a77da36cc922b59b536c1f7ad89a623ba2d344542357e` and RBF SHA-256 `54a53004dcf8fe1c1149fd2e82dc4e07c5209c127ecd0dacc6790534c1daf616`.
- Kit software bundle `6b47389a283a3aca43dffbe2d60c9a52c6cd129f537a67987e740d3a8ba31246` and loaded window driver `c57cf9c51e5af9df`.
- Executed buffered receiver SHA-256 `97f0590935bcc42c1e3ec57fe2bb82f575c0782abb39f7397711556d0da7a4e3`.
- Evidence directories `out/pc386-network-soak/kit-b-20170996b9-20261202T153417/` and `out/pc386-network-soak/kit-b-20170996b9-20261202T154655/`.

All three runs verified the named baseline image and software after Stop. The kit
returned to idle with no remaining lease or test files and without a reboot.
The focused reader, receiver and recorder tests and `make check` passed.
