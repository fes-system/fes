# TamaGo Simple Shell (`shell/`)

Minimal, pure-Go, transport-independent command shell for bare-metal TamaGo.
Intentionally supports single commands with basic quoting, filesystem access,
SCP transfer (`-t`/`-f`, `-r`, `-p`), and built-in diagnostic tools — no pipes,
subshells, globs, or scripting.

- **Filesystem (read-only always):** `pwd`, `cd`, `ls [-l] [-a]`, `stat`, `cat`,
  `head`, `tail`, `hexdump`, `sha256`, `df`.
- **Filesystem (when `FS.Writable()` is true):** `mkdir [-p]`, `rm [-r]`, `mv`,
  `cp`, `write <path>` (reads stdin up to `MaxWriteBytes`, default 16 MiB), and
  `scp -t|-f [-r] [-p] <path>`.
- **Tools:** `help`, `dmesg [-n]`, `status` (`diag`), `net [status|dhcp|static ...]`,
  `boot [status|next|default|switch]`, `clear`, `date`, `packages`, `uname`,
  `echo`, `reboot`, `poweroff`, `exit` (`quit`).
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
GOWORK=off go -C platform/embedded/tamago test -race -count=1 ./shell
```
