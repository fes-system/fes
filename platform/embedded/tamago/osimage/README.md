# osimage

`osimage` keeps a DE25 TamaGo kit on its update channel's dual-boot FIT
([ADR 0012](../../../../docs/adr/0012-os-images-follow-update-channels.md)).

`cmd/fpgaload` starts a `Follower` once the startup trial is finalized. It
reads the official catalog for the channel Settings selects (the signed
index, then the `de25-nano.tamago` entries' `fes.os-image` descriptors) over
the kit's network, with the TLS roots from `x509roots/fallback` and the
SNTP wall clock (DHCP builds sync it from `pool.ntp.org` unless built with
a fixed server).

- A newer FIT is **automatic** when the kit runs an older image of the same
  channel. A kit running any other FIT, such as a development build from
  `deploy.py`, is offered the image in Settings > Updates > System image
  but is not changed on its own.
- The follower checks two minutes after start, then hourly. A check that
  cannot reach the channel (no clock or network yet) is retried after 2, 4,
  8, 16 and 32 minutes, then hourly. It downloads an
  automatic FIT into memory (at most 16 MiB) and checks its SHA-256 and FDT
  header. Nothing is written to the card yet.
- Once the kit has had no input and no game for 15 minutes, it installs the
  FIT through the existing upload path (`FES/UPLOAD.BIN` plus a pending
  `FES/TRIAL.CFG`, with the old FIT kept as `UPLOAD.BAK`) and restarts. The
  new FIT confirms its own trial after MENU and the agent come up
  (`FinalizeStartupTrial`); a FIT that does not come up is rolled back by the
  selector.
- After a rollback the kit records the failed FIT in `FES/OSFAILED.TXT` and
  does not install it again on its own; Settings can still retry it.

`Follower` implements `tenfoot.OSImageService` and is tested on the host;
`cmd/fpgaload/os_image.go` binds it to the card and the network.
