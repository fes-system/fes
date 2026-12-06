# Game Boy Advance RTC on Kit A

Tenfoot launched the 16 MiB Pokémon Emerald cartridge with the unmodified
MiSTer `GBA_20260530.rbf`. The player set the bedroom clock and saved the game.
Stop returned to native MENU and wrote 128 KiB of Flash plus the core's
512-byte RTC sector. About two minutes later, a fresh Tenfoot launch found the
same record byte for byte. Continue restored player ABC to the bedroom, where
the clock had advanced. Across the two Stops, the RTC and host each advanced
152 seconds, and the Flash bytes were unchanged.

The runtime bundle and unchanged RBF are identified in the bring-up receipt.
Kit A restored its designated baseline bundle on the same boot. This run
qualifies Emerald across Stop and relaunch, not a kit power cycle or other
RTC titles.

[Bring-up receipt](result.json) · [Capture archive](ARCHIVE.md)
