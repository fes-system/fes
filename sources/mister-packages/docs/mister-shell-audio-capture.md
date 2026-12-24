# MiSTer shell audio capture

`fes.mister-shell` 1.10 lets the HPS read the sound a MiSTer port is playing.
The [contract](../packages/abi/fes_mister_shell.yaml) emits these symbols; the
offsets are relative to `FesMisterShellPeripheralOffset`.

| Symbol | Value | Use |
|---|---|---|
| `FesMisterShellAudioCapCsrOffset` | `0x38` | read `{0x4143, 0, overflow, full, empty, level[11:0]}`; write `FesMisterShellAudioCapClear` to empty the FIFO and clear overflow |
| `FesMisterShellAudioCapPopOffset` | `0x3c` | read one stereo frame, signed 16-bit left in `[31:16]` and right in `[15:0]`; 0 when empty |
| `FesMisterShellAudioCapMagic` | `0x4143` | the CSR's upper half on a shell that has the FIFO |
| `FesMisterShellAudioCapLevelMask` | `0x0fff` | the frames waiting, up to 2048 |
| `FesMisterShellAudioCapOverflow` | `0x4000` | frames were dropped since the FIFO was last cleared |

The shell adds a frame every 1/48,000 second while the core runs. When the FIFO
is full it drops the new frame and sets overflow. A reader checks that VERSION's
minor is at least 10 before it touches either offset: on an older image they are
not registers, and an access sets `FesMisterShellFaultAddress`.
