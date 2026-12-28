# 0017. Experimental Cores Have Their Own Feed, Updated per Core

- **Status:** Accepted
- **Date:** 2026-12-28
- **Links:** [ADR 0009](0009-release-channels-and-cadence.md), [ADR 0010](0010-signing-key-hierarchy.md), [ADR 0015](0015-fes-is-a-leaf-distribution-repository.md)

## Context

A pushed core reaches a kit only after its pin moves, a nightly builds every
moved core, and the kit tests pass. That can take two days. Someone who works
on a core, or wants to try it early, needs that build within hours and accepts
that it may not work.

ADR 0009 gives experimental to cores that passed the conformance corpus, signed
by hand on Deano's machine (ADR 0010). It is one more setting of the kit-wide
update channel, so following it would move every core, the kit software and the
OS image together. The `v2/experimental` path holds test OS images.

## Decision

- Experimental cores are a separate catalog, publisher `org.fes.experimental`,
  at `https://catalog.fes-system.org/v2/experimental-cores`. It lists cores and
  nothing else. Kits never take kit software or OS images from it.
- A core enters it when a commit on its repository's published branch builds
  and passes the producer's timing and seal checks. There is no pin PR,
  conformance run or kit test, and no promise that the core works. Seal and
  timing rules apply unchanged.
- Each core moves by itself. A core that fails to build keeps its last row, and
  no other core waits for it.
- Kits have the catalog built in and switched off. **Settings › Updates ›
  Experimental cores** turns it on. An installed core gets updates only from
  the catalog it was installed from. Installing the other catalog's row in Get
  More switches it.
- A feed that can't be read holds back no updates from the other catalogs.
  Catalog sources shows its error.
- The build host signs the feed with its own online key. The root key certifies
  that key for this publisher and the `experimental` channel only.

This replaces the experimental cell of the "Each core" row in ADR 0009, and the
"signed on Deano's machine" rule of ADR 0010 for this feed. Stable and nightly
keep their rules.

## Consequences

- A leaked experimental key can reach only kits that turned the feed on, and
  only with cores.
- A build in this feed is no evidence for nightly or stable. Those still build
  from the pins in the distribution repository.
