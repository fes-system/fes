# Family icons

Original anti-aliased RGBA hardware silhouettes for the four v1 computer
families (`zx81.png`, `spectrum.png`, `atari-st.png`, `c64.png`), generated
deterministically at `320×200` (from a 4× supersampled raster) for FES without
third-party artwork or trademarks.

Regenerate from the repository root:

```sh
go run sources/FogCast/ui/rooms/stdlib/icons/generate.go
```
