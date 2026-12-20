# 0003. Standardize on Tenfoot as the Sole Interactive UI

- **Status:** Accepted
- **Date:** 2026-12-02
- **Links:** archive DeanoC/fes#2553, [FogCast README](../../sources/FogCast/README.md)

## Context

FogCast previously maintained both the native SDL3/framebuffer Tenfoot interface and a 28k-line vanilla-JS browser SPA served by `hostapi`. Maintaining two interactive frontends doubled API surface churn, Playwright/Node CI complexity, and documentation drift while Tenfoot became the real daily-driver UI.

## Decision

Make Tenfoot the sole interactive UI for FES. Merged in archive DeanoC/fes#2553, this removes the browser SPA from `sources/FogCast/internal/hostapi` and serves only a minimal, zero-JS read-only status page at `/` alongside the versioned JSON HTTP API (`/api/v1/health`, `/api/v1/status`, etc.).

## Consequences

- Host management and game launching go through Tenfoot or the JSON API directly.
- Node/browser-SPA bundle maintenance is eliminated from FogCast host API development and testing.
