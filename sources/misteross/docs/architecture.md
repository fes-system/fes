# Current build architecture

misteross has two jobs. [OSS place-and-route testing](oss-pnr.md) proves
Cyclone V primitives and freeze-scaffold carts with Yosys, nextpnr-mistral and
Mistral. [Cores](cores.md) changes or adds a described FES package, or the
board-firmware splash. This file is the build contract for both: identity,
lanes, compilers and package bytes. It is not a task list and not the
experiment-by-experiment record. That record is the
[OSS experiment catalog](oss-experiments.md). Files under `validation/` record
a date. They are not current instructions.

Which choices are the current standard, and the order for retiring older
paths, is the FES [core alignment](../../../docs/core-alignment.md) currency
contract. Retirement order stays there. This file records the build
mechanisms in the tree.

Network deployment and target lifecycle are outside this module. FogCast owns
selection and transfer. libmister-runtime programs the FPGA.

The shared Go expansion library also reads format2 DE25 partial assets. Their
canonical metadata binds one opaque vendor image to the exact format5 package,
base hash, guest build and frozen controller/root/interface/clock-reset/POF0
identities. `ComposeStatic` selects the sealed default empty persona or one
matching asset, returning the identities and sizes of two unchanged images.
`StaticCompositionID` validates and hashes the same receipt without payload
admission, so request/status consumers use the same domain and bounds.
It opens no device and performs no bit editing. The format1 CRAM linker refuses
these assets. Format1 identities and framing remain covered by the existing
full expansion suite. This preparation grants no normal package seal, runtime
programming profile, physical PR or timing acceptance.

## Architecture sections

This index keeps high-level entrypoints concise and links to topic files under [`architecture/`](architecture/):

| Topic | File | Covers |
| --- | --- | --- |
| DE25-Nano & embedded control | [architecture/de25-board.md](architecture/de25-board.md) | Embedded control endpoint, DE25-Nano board diagnostics |
| Identity, recipes & lanes | [architecture/identity-and-lanes.md](architecture/identity-and-lanes.md) | Functional input identity, PnR recipes, build lanes, SDRAM external timing, shared compilers, experiments, freeze-scaffold cartridges, video parts & display plane |
| Z80, Pong & Sinclair cores | [architecture/cores-z80.md](architecture/cores-z80.md) | ColecoVision, SG-1000, Master System, Pong, ZX81, ZX Spectrum |
| Apple II, C64 & Atari ST cores | [architecture/cores-6502-68k.md](architecture/cores-6502-68k.md) | Apple II, Commodore 64, Atari 520ST |
| IBM PC/XT, PC/AT 286 & RISC-V cores | [architecture/cores-x86-riscv.md](architecture/cores-x86-riscv.md) | PC/XT, PC/AT 286 CPU slice, RISC-V |
| DE25 Pentium-class PC (experimental) | [P5 architecture and simulation](../cores/fes-pcp5/README.md) | U/V integer pairing, independently scheduled x87, lean AT motherboard, Pentium oracle and DOS Quake workload |
| Packages, ownership & menu | [architecture/packages-and-menu.md](architecture/packages-and-menu.md) | Shared native kit client, core package boundary, FPGA producer/RTL ownership, native menu display |
