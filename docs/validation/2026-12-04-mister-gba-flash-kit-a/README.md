# Game Boy Advance Flash on Kit A

Tenfoot launched the 16 MiB Pokémon FireRed Rev 1 cartridge with the stock
MiSTer `GBA_20260530.rbf`. The cart declared 128 KiB Flash and no RTC. I
saved player AAA in Pallet Town, then saved again after moving one tile.
Stop returned to native MENU and wrote a 128 KiB record with data in both
64 KiB banks. A fresh Tenfoot launch found that record byte for byte.
Continue loaded player AAA at the saved position.

On the same bundle, Wario Land 4 started with empty slots. File B on Hard
saved to the existing 32 KiB SRAM layout. Stop returned to native MENU and
a fresh launch found the identical record. Selecting File B loaded Entry
Passage. Both runs stopped cleanly, and Kit A restored its designated
software bundle on the same boot.

[Bring-up receipt](result.json) identifies the tested source and bundle.
[Archive](ARCHIVE.md) contains the matching HDMI frames. The PR records the
exact-head rerun.
