# Built-in arcade games

These are the `.mra` files of the FES arcade ports, copied unchanged from the
`releases` folder of each fork, or from Jotego's `jtbin` for the JTCORES. They
hold no ROM dumps: each one says which ROMs of a MAME set the core needs and in
what order. Those from `jtbin` are GPL-2.0, as each file says, and also carry
the board settings the core reads, the first contents of the settings memory
(EEPROM) and, for Wonder Boy III, a replacement for the undumped 8751 program.

With them, a MAME zip in an arcade library is a game without an `.mra` file
beside it (`catalog/arcade_builtin.go`).

| Core | Fork, at commit | Files |
| --- | --- | --- |
| `mister.arkanoid` | `Arcade-Arkanoid_MiSTer` 6f2de7f0d9f0 | Arkanoid |
| `mister.druaga` | `Arcade-Druaga_MiSTer` 0fa9162333f5 | Dig Dug II, Grobda, Mappy, Motos, Pac & Pal, Super Pac-Man, The Tower of Druaga |
| `mister.jtcps1`, `mister.jtcps15`, `mister.jtcps2`, `mister.jts16b` | `jotego/jtbin` 10b695466344 | every game in `mra`, without `_alternatives` |
| `mister.jts16`, `mister.jts18` | `jotego/jtbin` 10b695466344 | System 16A and 18 main sets. Use an explicit MRA for Quartet 2 because its parent zip also names Quartet. |
| `mister.jtoutrun`, `mister.jtharier` | `jotego/jtbin` 149b149f8c89 | Out Run, Turbo Out Run, Space Harrier, Enduro Racer and Hang-On |
| `mister.jtshanon` | `jotego/jtbin` 149b149f8c89 | Super Hang-On |
| `mister.ladybug` | `Arcade-LadyBug_MiSTer` e59ccc75e5b1 | Cosmic Avenger, Dorodon, Lady Bug, Snap Jack |
| `mister.pacman` | `Arcade-Pacman_MiSTer` 74cfbff5c5e9 | all but Pac-Manic Miner, which reads no zip |
| `mister.pengo` | `Arcade-Pengo_MiSTer` 6b3c996a85af | Pengo |
| `mister.taitosj` | `Arcade-TaitoSystemSJ_MiSTer` 28a347bf9dba | the main games, without `_alt` and `_non working` |
| `mister.timepilot` | `Arcade-TimePilot_MiSTer` ad3f2915cb96 | Time Pilot |

A new arcade port adds its files here in the PR that pins it. No two files may
name the same zip, except the zip of a chip many boards share
(`arcadeDeviceZips`: `qsound.zip`). Go can't embed a file with an apostrophe in
its name: write it as `%27`.
