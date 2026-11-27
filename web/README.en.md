# Bid Workbench

Bid Workbench is a native, single-user web workspace for tender proposals. The browser handles interaction. Go handles file parsing, background jobs, and export. PostgreSQL stores project state, and the server filesystem stores uploads, sessions, and exported files. C# OpenXmlHelper produces Word documents.

[简体中文](README.md)

## Using the workbench

Sign in at the deployment's HTTPS address using a workbench account. Configure your text and image models in Settings, then upload a tender document. The workbench supports lot selection, outlining, technical chapters, commercial templates, credential attachments, job recovery, AI revisions, Word downloads, and paginated PDF previews. It also includes feasibility reports, knowledge and template libraries, document checks, and batch Word conversion.

Local parsing is the default. MinerU Advanced can be configured when needed.

## Deployment and releases

The deployment administrator builds and updates the web frontend, Go API, and supporting services on the server. Refresh the browser to load a published version. Settings → About provides the installed version, release notes, and corresponding source.

- [Web deployment](yibiao-web/deploy/README.web.md)
- [Feature matrix and acceptance](docs/web-migration/feature-matrix.md)

## License and attribution

This project is based on OpenBidKit and is licensed under the GNU Affero General Public License v3.0. Original author attribution and copyright are in [NOTICE](NOTICE). The full license is in [LICENSE](LICENSE).
