# TinySoundFont source receipt

This directory vendors the single-header TinySoundFont synthesizer (`tsf.h`)
from `https://github.com/schellingb/TinySoundFont` at commit
`a3621a19c6504885cd9583e6e26c35bc954fc8ec`. TinySoundFont is licensed under
the MIT license in `LICENSE`.

SHA-256 digests of the copied upstream files:

```text
ef10cb839de73fb6d5d32ea7151979e87809a6df70dc7e7ee8457ae1c9e7aa7e  LICENSE
70d55963c98f60ebb81518eaa1f25d46888d5180eb5f5289fd6b74ffc177d197  tsf.h (upstream CRLF)
997092e442e930a226080c33ea9f5f7648ac31b8098a8e00d36fc7e7e0568cc3  tsf.h (LF line endings for check_diff.py)
```

Local modification: converted `tsf.h` CRLF line endings to LF (and trimmed
trailing spaces/tabs) so `scripts/check_diff.py` (`git diff --check`) passes.
No code or logic changes were made.
