# FesOS Simple Shell (`shell/`)

Minimal, pure-Go, transport-independent command shell for bare-metal FesOS.
Intentionally supports single commands with basic quoting, filesystem access,
SCP transfer (`-t`/`-f`, `-r`, `-p`), and built-in diagnostic tools — no pipes,
subshells, globs, or scripting.

- **Filesystem (read-only always):** `pwd`, `cd`, `ls [-l] [-a]`, `stat`, `cat`,
  `head`, `tail`, `hexdump`, `sha256`, `df`, `du [-s]`, `find [path] [-name glob] [-type f|d]`,
  `grep [-i] [-n] [-l] <pattern> <path...>`, `unzip -l <archive.zip>`.
- **Filesystem (when `FS.Writable()` is true):** `mkdir [-p]`, `rm [-r]`, `mv`,
  `cp`, `write <path>` (reads stdin up to `MaxWriteBytes`, default 16 MiB),
  `unzip <archive.zip> [-d dest]` (zip-slip protected), `sync`, and
  `scp -t|-f [-r] [-p] <path>`.
- **Filesystem check:** `fsck [-y|--fix] [fat|ext4|all]` (FAT32 check + safe
  repair of dirty bit, secondary FAT mirror mismatches, orphan clusters when no
  cross-links/broken chains exist, and FSInfo hints; ext4 is read-only
  superblock/group-checksum/root-inode verification — use `boot next linux` for
  `e2fsck`).
- **Capture:** `screenshot [--raw] [-|path]` (PNG grab from the live Tenfoot
  framebuffer; defaults to `/FES/SCREEN.PNG`; `-` streams raw PNG bytes over
  non-interactive SSH or with `--raw`).
- **Network & time:** `net [status|dhcp|static ...]`, `ping [-c count] [-W timeout_ms] <host|ip>`,
  `dns <host> [@server]`, `ntp [status|sync]`, `date`.
- **Hardware & core control:** `usb [status|eject]` (`lsusb`; shows `/usb0`
  Mass Storage FAT32 mount status and safely unmounts), `hdmi [status|reinit]`,
  `audio [status|test [left|right|both|sweep]]`,
  `bt [status|pair [secs]|stop|forget <mac>]`, `core [status|media|stop]`,
  `packages [list|install [--select] <path.fcore>|select <core> <pkg>|rm <pkg>|refresh]`.
- **System & recovery:** `help`, `dmesg [-n]`, `status` (`diag`),
  `ssh [status|enable <user> <pw> [port]|password <pw>|port <p>|disable]`,
  (`ssh` changes apply at once; see [`sshd/`](../sshd/README.md)),
  `devmode [status|on|off|hold on|hold off]`,
  `boot [status|next|default|switch|rollback [--reboot]]`,
  `backup [list|<dest.zip>]`, `restore [-l] <archive.zip>`,
  `clear`, `uname`, `echo`, `reboot`, `poweroff`, `exit` (`quit`).
- **Interactive editor:** Lightweight VT100 line editor with history (32 entries),
  backspace, cursor movement (`Ctrl-A`/`Ctrl-E`/arrows), `Ctrl-L` (clear screen),
  `Ctrl-U`, `Ctrl-C`, and `Ctrl-D`.

## Local Access (No Password / SSH / Network)

- **UART serial console:** Press `Ctrl-]` (`0x1d`) anytime in Tenfoot to enter
  the local shell directly over UART (periodic `FES_NATIVE_MENU_STATE` telemetry
  is muted until `exit`). `Ctrl-B` keeps its dual-boot switch-to-Linux shortcut.
- **On-screen HDMI console:** Launch **System Shell** from **Home → Systems →
  Utilities** (alongside RAM Tester), **Settings → About → Diagnostics → System
  shell**, or press `Ctrl-Alt-T` on an attached USB/BT keyboard. Type `exit`,
  `Ctrl-D`, `Escape`, or `Ctrl-]` to close (gamepad `B` closes, `Up`/`Down`
  scrolls).
- **Rescue fallback:** On startup/network/runtime panics, non-auto-reboot builds
  drop straight into the UART rescue shell (`dmesg`, `boot`, `net`, `reboot`).
  Auto-reboot builds (`panic_reboot`) pause 5 seconds waiting for `Ctrl-]`
  before resetting.

## Verification

```sh
GOWORK=off go -C platform/embedded/fesos test -race -count=1 ./shell
```
