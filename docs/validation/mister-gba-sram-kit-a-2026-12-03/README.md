# Game Boy Advance SRAM on Kit A

A fresh Tenfoot entry booted the 8 MiB *Wario Land 4* cartridge with the
stock MiSTer `GBA_20260530.rbf`. The two save slots initially showed No
Data. I selected File B on Hard and stopped to native MENU. The runtime
published a 32 KiB SRAM record for the library entry and ROM digest.

A second Tenfoot launch found the same record byte for byte. The game
showed File B on Hard at Entry Passage and loaded into Entry Passage when
selected. The second Stop also returned to MENU. Kit A restored its
designated software bundle on the same boot.

The HDMI frames from that run (empty slots, native MENU after Stop, File B
after relaunch, and loaded Entry Passage) are archived on Wizball. See
[ARCHIVE.md](ARCHIVE.md) for the location, manifest digest, and retrieval
command.

[Validation receipt](result.json) records the first bring-up run at
`5314baa2b`. The PR discussion records acceptance on the reviewed commit.
