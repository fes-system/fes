# RAM Tester corresponding source

`fes.ramtest` RTL is licensed under GPL-2.0-or-later. The full GPL version 2
text is in [COPYING](COPYING); recipients may choose version 2 or a later version.

The public source repository for FES is:
https://github.com/fes-system/fes (the archived standalone misteross repository
and the pre-cutover `DeanoC/fes` repository are not active public sources).
The OSS 100 MHz package sealed for archived PR #381
(`2c0a2507b6cb6c6c913c65064750bd1b32568b842151857af7b1d4386b899d93`) came from
pre-cutover commit `5290d6462dbddebe170714ef2245d45dad814e07`, which is not in
the fresh `fes-system/fes` snapshot history (ADR 0005). Do not ship that legacy
package without resealing from `fes-system/fes`; new builds emit their exact
public archive URL at `https://github.com/fes-system/fes/archive/<commit>.tar.gz`.

To build from a `fes-system/fes` commit, check out that commit and from
`sources/misteross`, prepare the pinned toolchain with
`make toolchain-fes-ramtest`, then build with `make build-fes-ramtest-100`.
The source paths and instructions are in `cores/fes-ramtest/README.md`,
`scripts/build_fes_ramtest.py` and its `toolchain.lock` at that commit.

For every image assembly, `image/scripts/ramtest-notices.py` generates a new
source notice from the installed package's sealed `manifest.toml`, rather than
from the image's selected commit. The image installs that notice and COPYING
under `/usr/share/mister-runtime/core-notices/fes.ramtest/<package-id>/`,
adjacent to `core-packages/<package-id>/core.rbf`. The notices remain outside
the closed two-member package, so its identity and runtime admission are unchanged.
Later bitstreams carry their own exact producing revision in that generated
notice; the package above remains the reviewed artifact reference.
