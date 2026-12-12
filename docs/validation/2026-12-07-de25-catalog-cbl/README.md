# DE25 catalog packages: CBL smoke, 7 December 2026

Seven DE25 packages built at `34bb48379aa3` with Quartus Pro 26.3 by the
`boards/de25nano/producers` recipes. Each recipe exports a package only after
package timing admission. Each package then ran the exact-head lifecycle smoke
on Kit D25 CBL (TRWU8CBL) in its own claim: install, launch with its firmware,
HDMI video, stop, Home, then `scripts/de25_restore.py` and release.

| Core | Model | .fcore SHA-256 | Smoke |
| --- | --- | --- | --- |
| `fes.atari-st` | 520st | `ea37ee15f651613f2285fa6733a28ba436cb224983a3e10c639cfa32bd51d63c` | PASS, restore PASS (21/21) |
| `fes.c64` | pal | `2cc8ddab40b37772525c8376cc7ef3422574630f3179ee0b338891d2f4597a4e` | PASS, restore PASS (21/21) |
| `fes.pc386` | 486sx | `a1a002de0ed9b252538feea05536afa82973b9474203b0c05bc83d284ddca711` | PASS, restore PASS (21/21) |
| `fes.pentagon` | pentagon | `0f6355ee50728c16951b244121cd6bae3496528c729bcdf83c89a6e87a6eec04` | PASS, restore PASS (21/21) |
| `fes.spectrum128` | 128 | `3ddf5dc188b748c06c19b4dad1814fd16797af2da2ef58b7b7c33821bb7b2e43` | PASS, restore PASS (21/21) |
| `fes.spectrum` | 48 | `718e22e1ae8b3ac2052f4fb6b30b77723a65abac0673834398f56fd6a2fad6cf` | PASS, restore PASS (21/21) |
| `fes.spectrum-plus3` | plus3 | `12d765f45716ab5c6839e16f4d05aaadbfab3b421d4229e32ab4a9462f7aa6eb` | PASS, restore PASS (21/21) |

Evidence for each claim is under `powerboat:/data/de25cat-cbl-hil-20261207T144114Z/`.
