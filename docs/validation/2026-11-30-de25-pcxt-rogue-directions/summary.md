# DE25 PC/XT Rogue eight-direction check, key by key (2026-11-30)

This completes the check that the
[29 November qualification](../2026-11-29-de25-pcxt-qualification/summary.md)
left PARTIAL in case 7 (Rogue play runs). That run pressed the eight keys
together and took one grab after them, so it couldn't show each direction on
its own.

It ran on the [sealed package](../2026-11-30-de25-pcxt-sealed/summary.md)
`3c9dc0b2…` (`.fcore` SHA-256
`9bdd51815d305748f2699443b835290ea530320eb6047a7ffa11757da414c32a`). It ran
on Kit D25 in the operator hold of the 30 November smoke run, at head
`2601daba`, on the same Rogue disk as the qualification.

## Method

The driver did three tries. Each try started a fresh Rogue game and named the
player `fes`. It then took a grab, and for each pair `(l,h)`, `(h,l)`,
`(j,k)`, `(k,j)`, `(y,n)`, `(n,y)`, `(u,b)`, `(b,u)` it:

1. pressed the key, then Esc;
2. took a grab;
3. pressed the opposite key, then Esc;
4. took another grab.

For each step, the move is the shift between the pixels that appeared and the
pixels that went, between consecutive grabs at 1920×1080. One text cell is
about 18 px across and 43 px down.

## Result: PASS

Try 2 shows all eight directions. Each key moves `@` one cell the right way,
and the opposite key moves it back.

| Key | Expected | Moved (dx, dy px) | Opposite key returned |
| --- | --- | --- | --- |
| `l` | right | +18, 0 | yes |
| `h` | left | −18, 0 | yes |
| `k` | up | 0, −42 | yes |
| `j` | down | 0, +42 (as `k`'s opposite) | yes |
| `y` | up-left | −18, −42 | yes |
| `n` | down-right | +18, +43 | yes |
| `u` | up-right | +18, −42 | yes |
| `b` | down-left | −18, +43 | yes |

The first `j` didn't move, because `@` started on the room's bottom row.
After `k` had moved it up, `j` moved it down.

Try 1 started next to walls. Every key that wasn't blocked by a wall moved
the right way: `l`, `h`, `y`, and `k`, `j`, `n`, `u`, `b` as opposites. In
try 3, a message stopped play after the second step, and the remaining grabs
are unchanged. No key moved `@` the wrong way in any try.

Game frames and the disk stay on Powerboat, in
`/data/claude-pcxt-t1/hrun-20261130-171345/hold`.
