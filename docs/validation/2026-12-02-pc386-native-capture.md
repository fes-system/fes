# pc386 native capture on DE10 Kit B

On 2 December 2026, the registered DE10 `fes.pc386` package from
`28d1f7797775bae954559b80c26f04cbaf210cb0` booted FreeDOS and ran Wolfenstein 3D.
The operator took a 320×400 native VGA screenshot and recorded 12 seconds of
gameplay and PCM through the HPS while the existing presenter drove HDMI. The
[pc386 guide](https://github.com/fes-system/fes-pc/blob/main/cores/fes-pc386/README.md#native-capture-on-de10)
has the capture commands.

| Kit B measurement | Scalar ARM reads | Aligned eight-word reads |
| --- | ---: | ---: |
| Native frames read | 68 | 178 |
| Source timestamp span | 11.87 s | 12.00 s |
| Average acquired rate | 5.7 frames/s | 14.8 frames/s |
| Copies discarded during slot reuse or CRC mismatch | 186 | 8 |

The second run recorded 74 distinct frames and 2,269 contiguous 48 kHz mono
blocks. The FFV1 file kept the 320×400 grid, tagged it for 4:3 display, and
repeated frames to the chosen 30 fps output rate. The guest ran near 70 Hz.
No scanout, presenter or overlay underflow counter increased, and the FPGA
capture-drop counter stayed unchanged. The kit stopped, returned to the
named baseline image and bundle without rebooting, and was released idle and
lease-free after verification.

- Package ID `c7a771ba32cc08b32c4a77da36cc922b59b536c1f7ad89a623ba2d344542357e`.
- RBF SHA-256 `54a53004dcf8fe1c1149fd2e82dc4e07c5209c127ecd0dacc6790534c1daf616`.
- Batched ARM reader SHA-256 `f5f5ec4410ad991655147c1a776a1ce84debfc9bc56a3c5575cda6ae16b9c1a3`.
- Quartus seed 1 passed the registered timing gate with setup slack +0.602 ns
  and hold slack +0.071 ns. The source-bound i386 lockstep report SHA-256 was
  `9970f292f429a44302a6c5299736c08ac44440f7582a5de1866af524cd299e4f`.

This diagnostic measures one DOS video mode over SSH with host-side encoding.
Higher resolutions and end-to-end A/V playback latency remain unmeasured.
