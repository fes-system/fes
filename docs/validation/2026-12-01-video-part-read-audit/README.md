# Video-part read observations, 2026-12-01

These six observations cover Coleco native and raster Direct/Scanlines and Atari ST Direct/Scanlines. They ran the unchanged producer entry points at FES head `af9d79f79b9d82ddd5d44f9a8c8acb04b43d7374` on authenticated GPU toolchains. The raw receipt and separate Python and compiler event files are preserved byte-for-byte in each named directory; `manifest.json` binds their hashes and separately records the selected shell/package identities, source revisions, producer hashes and observed result. No kit was touched and no HIL acceptance is claimed.

| Variant | Producer outcome | Python events | Identity enumeration | `pipe:` pseudo-paths | Compiler events |
| --- | --- | ---: | ---: | ---: | ---: |
| coleco-native-direct | completed | 1836 | 990 | 358 | 6 |
| coleco-native-scanlines | timing failure | 1019 | 495 | 181 | 6 |
| coleco-raster-direct | completed | 1836 | 990 | 358 | 7 |
| coleco-raster-scanlines | completed | 1836 | 990 | 358 | 7 |
| atari-st-direct | completed | 1801 | 1026 | 358 | 7 |
| atari-st-scanlines | completed | 1801 | 1026 | 358 | 7 |

Five producers completed and emitted part archives under their normal route/timing/CRAM checks. Coleco native Scanlines stopped at pixel 71.551231/74.250069 MHz; system was 53.989853/52.224773 MHz and audio 176.491348/12.288032 MHz. Its observer result is `failed`, and its logs do not constitute a completed producer or a sealed part. The initial native Direct setup attempt failed because its Verilator cache install was not ready; it is not one of the six results. Its original files remain in `out/video-audit-native-direct/` in the audit worktree, and their hashes are in the manifest.

The native Coleco observations used the retained shell built from `890e3f7452d0e225566a1b641bd5a01f9d07823a`; the raster Coleco and Atari ST shells were built at the recorded observer head. The manifest contains the full hashes and exact package IDs. The Atari ST runs used the factory part seed 5. A completed host producer on a particular shell does not establish hardware acceptance or transfer acceptance to a different shell or source.

Python audit events describe **attempted** opens and listings, not proof that each read succeeded. `identity-enumeration` marks reads made while the existing closure hasher enumerated inputs; these events are retained and cannot automatically be discarded as irrelevant. The remaining records are not a proven list of functional dependencies. The `pipe:[…]` entries are non-file descriptor targets that the original observer mistakenly treated as paths under the working directory. [#2518](https://github.com/DeanoC/fes/pull/2518) changed the observer to mark such targets as unresolved descriptors; these historical records are not rewritten.

The Python hook does not expose `dir_fd` for relative opens or arbitrary native syscalls, so an absent alias or unresolved event does not prove no alias or unobserved read occurred. The compiler tracer records its successful traced opens and listings, and its scope does not make the entire producer observation exhaustive. Escaping symlinks, directory-descriptor reads, native accesses and other aliases still need fail-closed coverage. These observations **do not establish safe narrowed source roots**. A future migration must add appropriate enforcement, cover each variant and producer, align factory inspection and historical record verification, and qualify any changed artifact through normal timing, sealing and applicable HIL.
