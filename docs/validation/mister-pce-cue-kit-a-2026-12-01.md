# MiSTer PC Engine CD BIN/CUE on Kit A

Tenfoot launched the 37-track, 143,474,352-byte Doraemon disc from its CUE.
The local Japanese System Card reached the Run prompt. Pressing Run reached
the game title and opening scene on HDMI.

| READ(6) start LBA | Sectors received and drained |
| ---: | ---: |
| 4000 | 2 |
| 4110 | 20 |
| 4002 | 112 |
| 5794 | 32 |

The stereo HDMI capture matched the source CD audio. The comparison used
distinct 0.35-second windows with consistent playback offsets.

| CDDA track | Matching windows | Mean correlation |
| ---: | ---: | ---: |
| 13 | 12 | 0.957 |
| 14 | 8 | 0.973 |
| 21 | 49 | 0.943 |

Tenfoot Stop returned to native MENU. The running image and boot ID
matched the preflight record. The original software bundle was selected
and active, and Kit A was idle and lease-free before release.

- Tested source `7c52ad0535bc26cfcd3ae7642019fc0f3a92d85f`
- Kit software bundle `3372b448e3042dd7b810a3fc157448fa6cbaa48916194693ed3bdf23f37e03a6`
- Running image `179affbbd949d38652742a35735acf5cc9754043ab70157aa51b6cc6a1eed018`
- Baseline software bundle `b21b5e1fa413e7fa8ab62327c460e624da6aa304dbd0ad2d95447bbe777453b0`
- Stock `TurboGrafx16_20260603.rbf` SHA-256 `06e07d5a73737d2b7a37c8b9a9fb95f6fe25acfde2a2a0e03b9936df66067988`
