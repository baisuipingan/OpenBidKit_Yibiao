# Upstream import record

This repository is a private working tree for **desktop (Electron) client** development of OpenBidKit / 一标.

## Source of truth

| Field | Value |
| --- | --- |
| Upstream repository | https://github.com/FB208/OpenBidKit_Yibiao |
| Upstream default branch | `main` |
| Imported upstream commit (full SHA) | `77a38f07db822daee0e4be80b84c2281c73d646e` |
| Imported upstream commit (subject) | `chore: update star history [skip ci]` |
| Import date (UTC) | 2026-11-16 |
| License | GNU Affero General Public License v3.0 (`LICENSE`) |
| Attribution | See `NOTICE` (must be preserved under AGPL-3.0 §7(b)) |

## Import method

Full upstream git history for `main` was fetched from the official repository and merged into this private repo with `--allow-unrelated-histories`, preserving license, copyright, and attribution files from upstream.

## Scope of this private repo

- **In scope:** official Electron + React desktop client and accompanying upstream tree as of the SHA above.
- **Out of scope:** any web-port / Vite web-API bridge work from third-party forks (including `baisuipingan/OpenBidKit_Yibiao` and its PR #1). That work is paused and must not be copied here.

## Remotes

After import, the `upstream` remote points at the official GitHub repository for future syncs:

```bash
git remote add upstream https://github.com/FB208/OpenBidKit_Yibiao.git
git fetch upstream main
```

## Local desktop-client patches since import

Small verified fixes applied on top of the imported SHA (see git history for details):

1. Nested `directory-generate` TOC front-matter export numbering in `client/electron/services/technicalPlanExport.cjs`.
2. Credential-library stored-path containment in `client/electron/services/credentialLibraryService.cjs` (delete/resolve path hardening; asset protocol already contained paths).
3. Plugin install hardening in `client/electron/services/pluginService.cjs`: reject non-2xx downloads, follow relative redirects, guard zip-slip on extract.
4. Permanent Fetch failures such as undici `bad port` are non-retryable in `client/electron/utils/aiRetry.cjs`.
5. `technical-plan:save-outline-selection` IPC now confirms via `taskService` (same as preload), instead of only writing the store.
6. Renderer fixes: feasibility outline/content selection revalidation; preserve illustration layout toggles when changing配图比例; knowledge folder delete uses functional state; knowledge reference save race guard; blind-check task updates skip UI step reset; outline selection dialog resyncs on task/selection change.
