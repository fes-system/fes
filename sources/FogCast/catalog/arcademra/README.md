# Built-in arcade games

These are the `.mra` files of the FES arcade ports, copied unchanged from the
`releases` folder of each fork. They hold no game data: each one says which
ROMs of a MAME set the core needs and in what order.

With them, a MAME zip in an arcade library is a game without an `.mra` file
beside it (`catalog/arcade_builtin.go`).

| Core | Fork, at commit | Files |
| --- | --- | --- |
| `mister.arkanoid` | `Arcade-Arkanoid_MiSTer` 6f2de7f0d9f0 | Arkanoid |
| `mister.ladybug` | `Arcade-LadyBug_MiSTer` e59ccc75e5b1 | Cosmic Avenger, Dorodon, Lady Bug, Snap Jack |
| `mister.pacman` | `Arcade-Pacman_MiSTer` 74cfbff5c5e9 | all but Pac-Manic Miner, which reads no zip |
| `mister.pengo` | `Arcade-Pengo_MiSTer` 6b3c996a85af | Pengo |
| `mister.taitosj` | `Arcade-TaitoSystemSJ_MiSTer` 28a347bf9dba | the main games, without `_alt` and `_non working` |
| `mister.timepilot` | `Arcade-TimePilot_MiSTer` ad3f2915cb96 | Time Pilot |

A new arcade port adds its files here in the PR that pins it. No two files may
name the same zip.
