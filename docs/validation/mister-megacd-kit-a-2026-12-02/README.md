# MiSTer Sega CD on Kit A

Tenfoot launched Lunar: The Silver Star in BIN/CUE and CHD on the same
DE10-Nano bundle with the unmodified MegaCD_20260603 RBF. Both 52-track
sources produced a byte-identical disc stream of 498,687,504 bytes. The
drive recorded 20 data-track starts in each run. Each HDMI recording
matched CDDA track 3 in 17 separate sample windows, with mean correlations
of 0.971 for BIN/CUE and 0.973 for CHD.

- [BIN/CUE HDMI video and CD audio](lunar-cue-final.mp4)
- [CHD HDMI video and CD audio](lunar-chd-save.mp4)
- [Before input](before-input.jpg) and [after moving down](after-direction.jpg)
- [Native MENU after Stop](native-menu.jpg) and [native FES Pong](native-pong.jpg)

On CHD, a gamepad moved Alex down the stairs and opened Nall's save menu.
The game wrote slot 1 at Dyne's Memorial. Tenfoot Stop returned to native
MENU, and native Pong launched and stopped twice on the same bundle.
After a separate Tenfoot launch of the CHD, Continue found slot 1 and
loaded Alex at the same stairs. The 8 KiB internal backup RAM was stored
in a checksummed, disc-bound record whose digest matched after relaunch
and Stop. The BIN/CUE run also stopped to MENU and launched native Pong
twice. The kit baseline image, active bundle, boot identity and idle,
lease-free state were verified at release.

- [Save confirmed](saved.jpg), [slot after relaunch](continue.jpg), and [restored position](loaded.jpg)
- [Source, bundle, RBF, backup and restore identities](result.json)
