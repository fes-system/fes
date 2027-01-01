# Shared floppy parts

A floppy drive that plays images of raw tracks, and the half of a floppy controller that
reads them. Such an image holds a disk that no list of sectors can, such as a copy-protected
original. Its format is in
[Images of raw tracks](../../../../../mister-packages/docs/computer-io.md#images-of-raw-tracks-fesmediapc-floppy-tracks-10);
`sources/FogCast/amigatracks` makes one from an IPF file.

| File | Contents |
| --- | --- |
| `floppy_tracks.sv` | The head over the image: flux transitions and the index hole at the speed that the image gives each cell, with noise where the disk has no signal |
| `floppy_clock.sv` | The head's clock enable from a faster machine clock |
| `floppy_separator.sv` | The data separator: cells of 2 us (MFM at 250 kbit/s) from the transitions |
| `floppy_reader.sv` | Sync marks, address marks, sector IDs and checksums: reads an ID, a sector or a whole track |

The head came from the FES Amiga, whose Paula takes the transitions directly. A machine
with a WD1772 or an 8272 adds its controller's registers, head movement and status around
the reader. Nothing here writes, so a machine protects such a disk against writing.

Low `listening` stops the reads of the image while the disk turns on. A machine whose
processor shares that memory holds it high only during a command.

`make -C sources/misteross sim-fes-floppy` checks the parts against models of the tracks.
