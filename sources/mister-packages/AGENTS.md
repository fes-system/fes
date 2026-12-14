# Repository policy

Development lives only in the [FES repository](https://github.com/fes-system/fes),
under `sources/mister-packages/`. The former standalone repository is archived.
Use a FES worktree and open PRs against FES; do not clone or update the old repository.

These rules apply to all work in this repository.

- Read `README.md` and `docs/schema.md` before changing
  package files or the emitter.
- Documentation describes present code in present tense. Planned work is
  labelled as planned.
- A commit that changes schema, platforms, or emitted symbols updates
  `README.md` or `docs/` in the same commit.
- Git history is the archive. Do not keep deprecated copies in the active
  tree.
- Names describe current use. Do not use numbered-stage or temporary
  experiment labels for active files.
- A definition change regenerates its consumers in the same FES change:
  run `make generate` from the FES root, then `make check`.
- Package YAML is the source of truth. libmister-runtime keeps generated
  C++14 headers as reviewed target text for the ARMv7 Linux HPS. Change
  `testdata/oracles/` in the same commit as any intentional constant
  change, and record the runtime commit in the oracle file. Do not
  hand-edit generated headers. Do not compile the runtime with a
  development-host toolchain.
- Do not add a connection solver, Verilog generator, SVD emitter, template
  CLI, or package-manager clone step without a demonstrated need and
  explicit approval. `core_source` files are pins, not clone recipes.
- Do not call this tree a catalog.
- Tests are proportional: parse, validate, and oracle-diff the real
  platform and system YAML. Do not invent a second SoC or a second
  system to prove the loader.
- Commit, push, and open PRs as needed for the requested work without additional
  approval. Only merging a PR requires review by Deano or by another agent or
  model reviewer (for example a Codex review or a domain-reviewer agent). Agents
  never merge on their own authority.
