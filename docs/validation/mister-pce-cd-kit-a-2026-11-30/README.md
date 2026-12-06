# MiSTer PC Engine CD diagnostic on DE10-Nano Kit A

Tenfoot launched the CD diagnostic twice on Kit A with the unmodified
TurboGrafx16_20260603 RBF. The runtime used the same `mister.pce` package as
the HuCard validation and booted the local Japanese Super CD-ROM² System
Card. Pressing Run loaded the original diagnostic from the disc. HDMI
showed red, green, and blue bands and measured 499 Hz on both channels from
the diagnostic's sound generator. All eight standard controller inputs lit
and cleared their indicators.

Both CD sessions stopped to native MENU. Tenfoot then launched and stopped
native FES Pong twice on the same bundle. The original Kit A image, boot ID,
and baseline bundle were verified after the supervisor completed its
maintenance lease. The kit was released with native MENU available and no
lease owner. The first restore check saw the maintenance lease still
finishing. It cleared without a reboot or another activation.

The [result](result.json) records the tested source commit, installed bundle,
image, media digest, and measured output. The disc has one Mode 1 data track.
Its local System Card firmware and IPL sector are input files to
`scripts/mister_pce_cd_diagnostic.py` under `sources/misteross`.
The test covers the CD boot path and in-game sound. Multi-track images,
CD audio playback, CHD, and direct BIN/CUE import remain outside this path.

- [System Card boot](system-card.jpg) and [program loaded from disc](cd-diagnostic.jpg)
- [HDMI video and stereo sound](cd-hdmi.mp4)
- [First pad group held](controller-first-held.jpg), [second group held](controller-second-held.jpg), and [all buttons released](controller-released.jpg)
- [Native MENU after Stop](native-menu.jpg) and [native Pong through Tenfoot](native-pong.jpg)
