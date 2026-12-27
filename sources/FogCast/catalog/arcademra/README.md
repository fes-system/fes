# Built-in arcade games

These are the `.mra` files of the FES arcade ports, copied unchanged from the
`releases` folder of each fork. They hold no game data: each one says which
ROMs of a MAME set the core needs and in what order.

With them, a MAME zip in an arcade library is a game without an `.mra` file
beside it (`catalog/arcade_builtin.go`).

| Core | Fork, at commit | Files |
| --- | --- | --- |
| `mister.arkanoid` | `Arcade-Arkanoid_MiSTer` 6f2de7f0d9f0 | Arkanoid |
| `mister.ladybug` | `Arcade-LadyBug_MiSTer` 015ad07a76d8 | Cosmic Avenger, Dorodon, Lady Bug, Snap Jack |
| `mister.pacman` | `Arcade-Pacman_MiSTer` 9319fed97a8d | all but Pac-Manic Miner, which reads no zip |
| `mister.pengo` | `Arcade-Pengo_MiSTer` 6c204c20a075 | Pengo |
| `mister.taitosj` | `Arcade-TaitoSystemSJ_MiSTer` 28a347bf9dba | the main games, without `_alt` and `_non working` |
| `mister.timepilot` | `Arcade-TimePilot_MiSTer` f72a3665bbdf | Time Pilot |

A new arcade port adds its files here in the PR that pins it. No two files may
name the same zip.
