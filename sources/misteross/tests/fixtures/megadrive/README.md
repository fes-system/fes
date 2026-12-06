# Mega Drive pad and tone cartridge

Assemble the CC0 cartridge using GNU binutils for m68k.

```sh
m68k-linux-gnu-as -m68000 -o pad.o pad-tone.s
m68k-linux-gnu-ld -Ttext=0 -e 0 --oformat binary -o pad.bin pad.o
```

SHA-256 of the 16384-byte ROM is
`b4aef987959fb8bfedca6c9a9dbba1830e16d45982c4073ecf67074104ccf590`.
The screen starts blue and silent. Holding Right turns it red and enables a
PSG tone. Releasing Right restores blue and silence.

Use the [upstream release RBF](https://github.com/MiSTer-devel/MegaDrive_MiSTer/blob/7365a137cfd8fa6f041e964d8b953159c0ec42d9/releases/MegaDrive_20260603.rbf)
on a single-SDRAM DE10-Nano. From the FES repository, run
`python3 sources/misteross/scripts/package_mister_megadrive.py MegaDrive_20260603.rbf megadrive.fcore`.
The wrapper checks the binary, then writes the unmodified payload into a
format-2 package. The manifest's build ID is the first 128 bits of the payload
digest. The runtime verifies the full payload digest and probes the core name.
