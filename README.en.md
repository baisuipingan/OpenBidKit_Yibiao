# MiloBid — AI Bid Production Platform

MiloBid is a native web AI bid production workspace for teams and bid engineers. Each account has its own workspace. The browser handles project management, guided bid authoring, interactive engineering charts, AI mock evaluation, and delivery review. The Go backend manages document parsing, multi-model preset routing, long-running Agent jobs, and export pipelines. PostgreSQL stores project, multi-document, and task state; server local storage holds uploads, sessions, and export artifacts; C# OpenXmlHelper and Chromium render sidecars produce editable Word (DOCX) files and paginated A4 PDF previews.

[简体中文](README.md)

## Sign-in and workspaces

Sign in to [MiloBid](https://bid.milorouter.com/) with your account and password. The app selects your workspace automatically. If an old sign-in page asks for a workspace ID, reload the page and sign in again.

Projects, documents, uploads, knowledge bases, company credentials, and custom templates are private to each account. Owners and administrators can configure models in their own workspace. Members have no Settings access. New workspaces do not inherit another account’s model keys.

## Core Capabilities

- **Projects and bid documents.** Create projects from the Projects (工程项目) workspace. A new workspace starts empty. Each project supports multiple bid documents and schemes, along with cloning, status tracking, and primary-bid selection (`technical_plan`, `business_response`, `special_scheme`, `feasibility_report`, `clarification`, `custom_text`).
- **Shared tender preparation.** Upload the main tender document, review and confirm the scoring criteria and disqualification rules, then confirm the engineering facts for the selected lot. Projects reopen at the current stage. Uploading an addendum prompts a review and preserves existing outlines and drafts.
- **Guided bid authoring.** A confirmed foundation unlocks outline generation. Each document keeps its own drafting assumptions and commitments.
  1. **Rubric-driven outlining and layout preview.** Review scoring coverage, add AI-assisted subchapters, preview open or blind bid layouts, and revise the outline.
  2. **Content authoring and engineering charts.** Write and validate long bids in batches, resume paused work, revise individual sections, and trim to a page budget.
  3. **Quality review and delivery.** Resolve consistency issues, fill business templates and credential attachments, download DOCX, preview or print paginated PDFs, and deliver finished bids by email.
- **Multimodal Drawing & BOQ Parsing**: Local parsing by default, enhanced with multimodal engineering extraction for `.png/.jpg/.webp` drawings/scans and structured technical summaries for multi-sheet Excel bills of quantities; MinerU Advanced parsing can be enabled as needed.
- **Editable Engineering Charts**: Built-in construction schedule editor (CPM critical path, Gantt & double-code network diagrams) and site layout workbench (basemap upload, draggable construction primitives, auto legend/north arrow), rendered in high resolution (automatic grayscale for blind bids) and embedded into exported Word documents.
- **AI Mock Evaluation & Multi-Variant Comparison**: Scores real bid drafts item-by-item against tender rubrics with deduction reasons, one-click section fixes, and side-by-side comparison across candidate schemes.
- **Supporting Modules & Compliance Checks**: Feasibility report authoring (Beta), layout template center, document knowledge base, enterprise credential library, duplicate check, rejection-item check, and blind-bid compliance check & auto-repair.
- **Model Presets & Commercial Operations**: Administrators configure workspace default models, up to 20 encrypted text model presets, and image models in Settings, alongside credit ledgers, preview-limit export unlocking, engineer assistance tickets, and SMTP delivery.

## Repository Layout

- `client/`: React 19 + TypeScript + Vite web frontend and shared pure modules (`client/shared/`).
- `milobid-web/`: Go backend API, PostgreSQL migrations (`00001..00040`), Pi Agent / Chromium Render sidecars, and Docker deployment configs.
- `openxmlhelper/`: C# .NET OpenXmlHelper Word engine.
- `docs/`: UI Design System and MiloBid v2 architecture & design specs.

## Documentation

- [Development handoff & local setup](开发交接.md)
- [Engineering guidelines (`AGENTS.md`)](AGENTS.md)
- [MiloBid UI Design System](docs/UI_DESIGN_SYSTEM.md)
- [MiloBid v2 Architecture & Specs](docs/milobid-v2/README.md)
- [Production deployment guide](milobid-web/deploy/README.web.md)
