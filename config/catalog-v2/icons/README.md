# Family icons

Original anti-aliased RGBA hardware silhouettes for the four v1 computer
families (`zx81.png`, `spectrum.png`, `atari-st.png`, `c64.png`), generated
deterministically at `320×200` (from a 4× supersampled raster) for FES without
third-party artwork or trademarks. The official catalog names them in each
core's `icon` (`../official.toml`), and kits draw the catalog copy.

Regenerate from the repository root:

```sh
go run config/catalog-v2/icons/generate.go
```
