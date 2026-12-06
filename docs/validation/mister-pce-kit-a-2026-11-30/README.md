# MiSTer PC Engine HuCard on DE10-Nano Kit A

The November 30 hardware run used source `485f05c0b7e4477bd489397249293318d9175c1d`
and the unmodified upstream TurboGrafx16_20260603 RBF in onboard DDR3 mode.
[Upstream RBF](https://github.com/MiSTer-devel/TurboGrafx16_MiSTer/blob/827d45f45799b8ab3a536510847f2108a92e81bd/releases/TurboGrafx16_20260603.rbf) · [Exact artifact identities and measurements](result.json)

- Tenfoot launched the original 32 KiB headerless HuCard diagnostic. HDMI showed
  red, green and blue bars and carried a 499 Hz tone on both audio channels.
  [HDMI clip](hucard-video-audio.mp4) · [Launch receipt](diagnostic-receipt.json)
- All eight standard pad inputs lit and cleared their indicators through the
  production session controller interface.
  [Up, Left, I and II](hucard-pad-first-held.jpg) ·
  [Down, Right, Select and Run](hucard-pad-second-held.jpg) · [Released](hucard-pad-released.jpg)
- Stop returned to [native MENU](native-menu.jpg), then Tenfoot launched
  [native FES Pong](native-pong.jpg) on the same bundle. [Pong receipt](pong-receipt.json)
- The backup diagnostic started with no record, wrote its signature, and
  stopped to MENU. After relaunch, Button II read the signature before any
  new write. The two complete 2 KiB Stop records matched byte for byte.
  [Write](bram-written.jpg) · [Readback](bram-loaded.jpg) ·
  [Backup record](bram-record.bin) · [Launch receipt](battery-receipt.json)

The designated baseline image and software bundle were verified after restore
on the same boot. Kit A was released idle with no activation pending.
