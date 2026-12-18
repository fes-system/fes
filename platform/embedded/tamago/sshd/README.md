# TamaGo SSH Server (`sshd/`)

Lightweight, pure-Go SSH server built on `golang.org/x/crypto/ssh` over
`network.Link.ListenTCP` for bare-metal TamaGo.

- **Auth:** Password and/or authorized public keys (`FES/SSH.JSON`), with
  constant-time checks, brute-force failure delay, and value-free parsing errors.
- **Hardware RNG gate:** Requires a hardware entropy backend
  (`psci.EntropySource.IsHardware()`) unless `AllowFallbackEntropy: true` is set
  explicitly (used only for QEMU without TRNG).
- **Host key:** Loads `FES/SSH_HOST.KEY` (Ed25519) when present; otherwise
  generates one from `crypto/rand` and persists it on writable storage.
- **Channels:** Interactive `shell` (with `pty-req`), single-command `exec`
  (including `write <path>` and legacy `scp -t`/`-f`), and the `sftp` v3
  subsystem so OpenSSH 9+ `scp` and `sftp` work directly.
- **Bounds:** Caps concurrent sessions (`DefaultMaxSessions = 4`) to protect
  `lneto`'s 8-connection listener pool.

## Verification

```sh
GOWORK=off go -C platform/embedded/tamago test -race -count=1 ./sshd
```
