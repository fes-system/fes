# PC Engine CD backup RAM on Kit A

The captures below show the original control and fix runs. The PR records
acceptance separately for each tested commit, including the candidate bundle
ID, backup RAM hashes and baseline restore. [Exact-commit acceptance receipts](https://github.com/DeanoC/fes/pull/2582)

*Ys Book I & II* froze on save confirmation on main `607cbcebef`. Stop
returned to MENU and found no changed backup RAM to publish. The control
frame remained unchanged after further pad input. [Control capture](control-frozen.jpg)

With the directory terminator fix at `6497c580f2`, the same stock
TurboGrafx16_20260603 RBF saved slot 1 at Minea Town. Tenfoot stopped to
MENU, relaunched the disc and loaded the slot through Continue. The 2 KiB
backup RAM record matched byte for byte after the second Stop.
[Saved](ys-saved.jpg) · [Continue](ys-continue.jpg) · [Loaded](ys-loaded.jpg)

A fresh *Doraemon* CHD launch used its own disc identity and left the Ys
record unchanged. The HuCard backup diagnostic and native Pong each
completed two cycles on the same bundle. Kit A restored its designated
image and software bundle on the same boot. [Original fix run receipt](result.json)
