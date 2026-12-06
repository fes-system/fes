# Game Boy Advance EEPROM on Kit A

Tenfoot launched the 8 MiB Mario Pinball Land cartridge on Kit A with the
unmodified MiSTer `GBA_20260530.rbf`. I scored 7,000 points and selected
Save & Quit. Stop returned to native MENU and wrote the core's 8 KiB
EEPROM backup record. A fresh Tenfoot launch found the same record byte
for byte. Load Game returned to the starting board with the same score.

The cartridge uses 512 bytes, and only the first 512-byte sector in the
record changed from its erased value. This does not qualify a cartridge
that uses the upper sectors of the core's EEPROM window.

On the same bundle, FireRed saved and resumed in Pallet Town from its
128 KiB Flash record. Wario Land 4 saved File B on Hard and loaded Entry
Passage from its 32 KiB SRAM record. Both records matched at relaunch.
All Stops returned to native MENU, and Kit A restored its designated
software bundle on the same boot.

[Bring-up receipt](result.json) · [HDMI archive](ARCHIVE.md)
