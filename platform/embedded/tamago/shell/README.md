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
- **Tools:** `help`, `dmesg [-n]`, `status` (`diag`), `net`, `date`, `packages`,
  `uname`, `echo`, `reboot`, `poweroff`, `exit` (`quit`).
- **Interactive editor:** Lightweight VT100 line editor with history (32 entries),
  backspace, cursor movement (`Ctrl-A`/`Ctrl-E`/arrows), `Ctrl-U`, `Ctrl-C`, and
  `Ctrl-D`.

## Verification

```sh
GOWORK=off go -C platform/embedded/tamago test -race -count=1 ./shell
```
