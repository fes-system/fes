# MiSTer Game Boy Advance diagnostic on Kit A

Tenfoot launched the 32 KiB GBA diagnostic on Kit A at `714b43d53` using
the stock `GBA_20260530.rbf`. Two runs displayed the RGB bars and lit all
ten input indicators when pressed. The indicators cleared on release.
[First five buttons](primary-buttons.jpg) · [Other five buttons](secondary-buttons.jpg) · [Released](released-buttons.jpg)

Kit A recorded the diagnostic's 440 Hz tone on both HDMI channels in
both runs. The diagnostic sends the same tone to left and right.
[HDMI audio](hdmi-tone.flac)

Both runs stopped to native MENU. Native FES Pong then completed two
launch-and-Stop cycles on the same bundle. The designated baseline was
restored on the same boot, and the kit was released idle.
[Native MENU](native-menu.jpg) · [Run receipt](result.json)

The diagnostic uses the core's built-in BIOS and volatile cartridge data.
