# 0001. Use Architecture Decision Records in `docs/adr/`

- **Status:** Accepted
- **Date:** 2026-12-02

## Context

Durable project decisions (ownership boundaries, UI surface choices, OS platform direction, and repository storage policies) were spread across multi-thousand-line architecture documents, closed PR descriptions, and `AGENTS.md` operational sections. New sessions and contributors lacked a short, indexed record of *why* those boundaries exist.

## Decision

Record enduring architectural and structural decisions as numbered Markdown files in `docs/adr/`, starting with a concise template ([0000-template.md](0000-template.md)) and index ([README.md](README.md)).

Architecture docs describe *how the current system works*; ADRs describe *why a structural choice was made* and what invariants or exit criteria apply.

## Consequences

- Architectural rationale stays easy to scan in under 50 lines per decision.
- Existing historical notes stay in place until superseded; new cross-cutting structural shifts add an ADR alongside the implementing PR.
