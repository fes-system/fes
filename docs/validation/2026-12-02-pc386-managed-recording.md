# Managed pc386 Record and Stop on DE10

Kit B passed a short managed Record/Stop case using the installed DE10
bundle and the same sealed FPGA artifact as the separate
[30-minute LAN soak and receiver-stall qualification](2026-12-02-pc386-native-network-soak.md).
This run qualified the target recording API, runtime worker, and lossless
host encoder together. It was not a second 30-minute managed recording.
The FogCast host API and CLI were tested separately against fixtures.

## Active game and recording

- Started FreeDOS and Wolfenstein through the kit's regular leased library
  session. The kit rejected Start for a stale core generation with HTTP 409.
- Started recording with the current lease and core generation. The
  installed reader connected directly to the host receiver, presented the
  one-time ticket and sent native video and PCM. Stop returned a terminal
  `complete` receipt and the connection ended with a matching `FVE1`
  video/audio count and no trailing data.
- Captured **456 consecutive 320×400 frames at 125875/1796 Hz** and
  **1,222 consecutive PCM blocks**. FFmpeg decoded the saved FFV1 and
  PCM clip. An independent comparison matched every video frame and all
  **312,245 aligned 48 kHz mono source samples** byte-for-byte, with zero
  dropped or duplicated frames. The encoder padded the 56-sample lead
  before PCM began on the shared timeline and added no trailing silence.
  The 12,129,240-byte MKV SHA-256 is
  `f0ed6c5c9844a93f5b578d1774d0b5a38d559343705998da5776428a5e5f61df`.
- Physical HDMI showed a gameplay HUD during recording and after Stop.
  The active core generation did not change. The HDMI frame counter
  advanced by 446 with no new scanout, presenter or plane underflows,
  FPGA capture drops, or CPU resets.

## Artifact and restore identities

- Kit software source `bf8898a6829a64e7a90844499b5646a1ef9ebb57`, bundle
  `cf7b74da62e8a5680c1b3644c34a02af55c22446cc4f93f0f446e8e0964a20da`,
  bundle tar SHA-256
  `b677799b04d218b0d1b046f014b3d1b421175b3fc3473cf513d1ebaa8f50d971`.
- Installed reader SHA-256
  `3dceb3ed1c6f5009844ebaa60c43b82469aa85929dc5d4377381b3d4429d156d`
  and loaded `fes_window` module version `c57cf9c51e5af9df`.
- FPGA package `c7a771ba32cc08b32c4a77da36cc922b59b536c1f7ad89a623ba2d344542357e`
  and RBF SHA-256
  `54a53004dcf8fe1c1149fd2e82dc4e07c5209c127ecd0dacc6790534c1daf616`.
- Evidence directory
  `out/pc386-managed-recording/kit-b-bf8898a682-20261202T170102/`.
  `session/managed-result.json` has the capture counts,
  `session/managed-decode-match.json` contains the independent comparison,
  and `session/frames/managed-hdmi-{during,after}.png` are the physical HDMI
  captures.

The kit session released its lease, stopped the owned core and removed
its files. The named baseline image
`179affbbd949d38652742a35735acf5cc9754043ab70157aa51b6cc6a1eed018`
and bundle `30e7be328a7f70f2e17b0f8b4a2b3b0743a90865c3df14dbd5a4d4efab88e56d`
were restored. The before/after boot and software snapshots compared
byte-for-byte, including the Kit B USB-storage quirk. The kit was left idle
and lease-free without a reboot and logged FREE.

The preceding bundle also passed the same case (447 frames and 306,137
aligned PCM samples, no padding) and verified its restore. The exact
bundle was rebuilt and retested after correcting the host API to report
a failed Stop as terminal immediately. The host regression covers a
failed Stop followed by a contradictory success receipt and complete wire
footer. It returns `failed` and publishes no file.

## Software checks

`make check` passed with the recording source. The focused FogCast Go and
race-detector cases, 32 capture tests, 34 kit bundle-builder tests and 17
image-side kit-software tests also passed. A separate runtime archive audit
reported an unexpected `src/native/mister_pce_cd.o` raw-I/O owner. The
same audit finding reproduced on the unchanged baseline.

The repository-wide `make test-changed` attempt reached its 24-minute
cap in parent `test_nano_source_retirement` regressions, before starting
its later lanes. It is not a full-suite pass. The worktree log is
`out/pc386-managed-recording/test-changed.log`.
