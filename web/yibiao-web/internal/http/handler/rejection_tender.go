package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/labstack/echo/v4"

	"github.com/patrick/yibiao-web/internal/http/httpx"
	"github.com/patrick/yibiao-web/internal/service"
	"github.com/patrick/yibiao-web/internal/service/rejection"
	"github.com/patrick/yibiao-web/internal/store"
)

const (
	rejectionTenderID       = "tender"
	legacyRejectionTenderID = "tender-1"
)

type rejectionTenderSource struct {
	ID       string `json:"id"`
	FileName string `json:"fileName"`
	Source   string `json:"source,omitempty"`
}

type rejectionTenderManifest struct {
	Sources   []rejectionTenderSource
	ScopedKey *uuid.UUID
}

type rejectionDocumentSelection struct {
	name, markdown string
}

func rejectionCheckParams(tenant, project uuid.UUID) store.GetRejectionCheckParams {
	return store.GetRejectionCheckParams{TenantID: tenant, ProjectID: project}
}

func lockRejectionProject(ctx context.Context, tx pgx.Tx, tenant, project uuid.UUID, shared bool) error {
	query := `SELECT id FROM projects WHERE tenant_id = $1 AND id = $2 FOR UPDATE`
	if shared {
		query = `SELECT id FROM projects WHERE tenant_id = $1 AND id = $2 FOR SHARE`
	}
	var projectID uuid.UUID
	return tx.QueryRow(ctx, query, tenant, project).Scan(&projectID)
}

func readRejectionTenderManifest(ctx context.Context, tx pgx.Tx, check store.RejectionCheck, source string) (rejectionTenderManifest, error) {
	var manifest rejectionTenderManifest
	var raw []byte
	err := tx.QueryRow(ctx, `SELECT sources, scoped_markdown_key FROM rejection_tender_manifests WHERE check_id = $1`,
		check.ID).Scan(&raw, &manifest.ScopedKey)
	if errors.Is(err, pgx.ErrNoRows) {
		if check.TenderFileName != "" {
			manifest.Sources = []rejectionTenderSource{{ID: legacyRejectionTenderID, FileName: check.TenderFileName, Source: source}}
		}
		return manifest, nil
	}
	if err != nil {
		return manifest, err
	}
	return manifest, json.Unmarshal(raw, &manifest.Sources)
}

func (h *Rejection) tenderSourcePath(check store.RejectionCheck, source rejectionTenderSource) string {
	if source.ID == legacyRejectionTenderID {
		return h.cachePath(check.TenantID, check.ProjectID, "tender", source.FileName)
	}
	return h.cachePath(check.TenantID, check.ProjectID, "tender-sources", source.ID)
}

func (h *Rejection) scopedTenderPath(check store.RejectionCheck, key uuid.UUID) string {
	return h.cachePath(check.TenantID, check.ProjectID, "tender-scoped", key.String())
}

func (h *Rejection) readTenderSources(ctx context.Context, check store.RejectionCheck, manifest rejectionTenderManifest) ([]rejectionDocView, error) {
	docs := make([]rejectionDocView, 0, len(manifest.Sources))
	for _, source := range manifest.Sources {
		doc := rejectionDocView{ID: source.ID, FileName: source.FileName, Source: source.Source}
		if source.ID == legacyRejectionTenderID {
			doc.Content = h.readDocumentContent(ctx, check.TenantID, check.ProjectID, "tender", source.FileName)
		} else {
			body, err := os.ReadFile(h.tenderSourcePath(check, source))
			if err != nil {
				return nil, fmt.Errorf("读取招标文件 %s: %w", source.FileName, err)
			}
			doc.Content = string(body)
		}
		docs = append(docs, doc)
	}
	return docs, nil
}

func combinedTenderContent(docs []rejectionDocView) string {
	parts := make([]string, 0, len(docs))
	for _, doc := range docs {
		parts = append(parts, doc.Content)
	}
	return strings.Join(parts, "\n\n")
}

func (h *Rejection) rejectionTenderDocuments(ctx context.Context, tx pgx.Tx, check store.RejectionCheck, source string) (*rejectionDocView, []rejectionDocView, error) {
	manifest, err := readRejectionTenderManifest(ctx, tx, check, source)
	if err != nil {
		return nil, nil, err
	}
	docs, err := h.readTenderSources(ctx, check, manifest)
	if err != nil || len(docs) == 0 {
		return nil, docs, err
	}
	var scopedContent string
	if manifest.ScopedKey != nil {
		body, err := os.ReadFile(h.scopedTenderPath(check, *manifest.ScopedKey))
		if err != nil {
			return nil, nil, fmt.Errorf("读取投标范围内的招标文件正文: %w", err)
		}
		scopedContent = string(body)
	}
	main := summarizeRejectionTender(docs, scopedContent)
	return &main, docs, nil
}

type rejectionTenderWorkspace struct {
	check   store.RejectionCheck
	details rejectionWorkspaceDetails
	tender  *rejectionDocView
	sources []rejectionDocView
}

func (h *Rejection) loadRejectionTenderWorkspace(ctx context.Context, tenant, project uuid.UUID) (rejectionTenderWorkspace, error) {
	var workspace rejectionTenderWorkspace
	err := pgx.BeginFunc(ctx, h.pool, func(tx pgx.Tx) error {
		if err := lockRejectionProject(ctx, tx, tenant, project, true); err != nil {
			return err
		}
		var err error
		workspace.check, err = h.q.WithTx(tx).GetRejectionCheck(ctx, rejectionCheckParams(tenant, project))
		if err != nil {
			return err
		}
		workspace.details, err = h.workspaceDetails(ctx, tx, workspace.check.ID)
		if err != nil {
			return err
		}
		workspace.tender, workspace.sources, err = h.rejectionTenderDocuments(ctx, tx, workspace.check, workspace.details.TenderSource)
		return err
	})
	return workspace, err
}

type rejectionTenderMutation struct {
	created []string
	retired []string
}

func (m *rejectionTenderMutation) write(path, markdown string) error {
	if err := writeRejectionMarkdown(path, markdown); err != nil {
		return err
	}
	m.created = append(m.created, path)
	return nil
}

func removeRejectionMarkdown(paths []string) {
	for _, path := range paths {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			slog.Warn("清理废标检查招标正文失败", "path", path, "error", err)
		}
	}
}

func (h *Rejection) mutateRejectionWorkspace(ctx context.Context, tenant, project uuid.UUID, create bool,
	change func(pgx.Tx, store.RejectionCheck, *rejectionTenderMutation) error,
) error {
	tx, err := h.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))

	mutation := &rejectionTenderMutation{}
	err = func() error {
		if err := lockRejectionProject(ctx, tx, tenant, project, false); err != nil {
			return err
		}
		q := h.q.WithTx(tx)
		check, err := q.GetRejectionCheck(ctx, rejectionCheckParams(tenant, project))
		if errors.Is(err, pgx.ErrNoRows) {
			if !create {
				return nil
			}
			check, err = q.CreateRejectionCheck(ctx, store.CreateRejectionCheckParams{
				TenantID: tenant, ProjectID: project, BidFileNames: []string{}, Step: "upload",
			})
		}
		if err != nil {
			return err
		}
		return change(tx, check, mutation)
	}()
	if err != nil {
		removeRejectionMarkdown(mutation.created)
		return err
	}

	if err := tx.Commit(ctx); err != nil {
		// A transport error during COMMIT leaves the database outcome unknown.
		// Keep staged files so a successful commit cannot point at deleted content.
		if errors.Is(err, pgx.ErrTxCommitRollback) {
			removeRejectionMarkdown(mutation.created)
		}
		return err
	}
	removeRejectionMarkdown(mutation.retired)
	return nil
}

func (h *Rejection) readTenderManifestForUpdate(ctx context.Context, tx pgx.Tx, check store.RejectionCheck) (rejectionTenderManifest, error) {
	extra, err := h.workspaceDetails(ctx, tx, check.ID)
	if err != nil {
		return rejectionTenderManifest{}, err
	}
	return readRejectionTenderManifest(ctx, tx, check, extra.TenderSource)
}

func (h *Rejection) retireTenderFiles(check store.RejectionCheck, old, next rejectionTenderManifest, mutation *rejectionTenderMutation) {
	surviving := make(map[string]bool, len(next.Sources))
	for _, source := range next.Sources {
		surviving[source.ID] = true
	}
	for _, source := range old.Sources {
		if !surviving[source.ID] {
			mutation.retired = append(mutation.retired, h.tenderSourcePath(check, source))
			if source.ID == legacyRejectionTenderID {
				mutation.retired = append(mutation.retired,
					h.legacyRejectionCachePath(check.TenantID, check.ProjectID, "tender", source.FileName))
			}
		}
	}
	if old.ScopedKey != nil {
		mutation.retired = append(mutation.retired, h.scopedTenderPath(check, *old.ScopedKey))
	}
}

func (h *Rejection) saveTenderManifest(ctx context.Context, tx pgx.Tx, check store.RejectionCheck,
	manifest rejectionTenderManifest, main rejectionDocView, items string,
) error {
	raw, err := json.Marshal(manifest.Sources)
	if err != nil {
		return err
	}
	if len(manifest.Sources) > 0 {
		_, err = tx.Exec(ctx, `
INSERT INTO rejection_tender_manifests (check_id, sources, scoped_markdown_key) VALUES ($1, $2, $3)
ON CONFLICT (check_id) DO UPDATE SET sources = EXCLUDED.sources, scoped_markdown_key = EXCLUDED.scoped_markdown_key`,
			check.ID, raw, manifest.ScopedKey)
	} else {
		_, err = tx.Exec(ctx, `DELETE FROM rejection_tender_manifests WHERE check_id = $1`, check.ID)
	}
	if err != nil {
		return err
	}

	status, extractionSource, signature, progress := rejection.StatusPending, "ai", "", 0
	if items != "" {
		status, extractionSource, signature, progress = rejection.StatusSuccess, "technical-plan", createTenderSignature(main), 100
	}
	_, err = tx.Exec(ctx, `
UPDATE rejection_checks
SET tender_file_name = $2, tender_source = $3, extraction_source = $4, invalid_items = $5, extraction_signature = $6,
    extraction_status = $7, extraction_progress = $8, extraction_error = NULL, extraction_message = '',
    active_document_tab = 'tender', updated_at = now()
WHERE id = $1`, check.ID, main.FileName, main.Source, extractionSource, items, signature, status, progress)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM rejection_findings WHERE check_id = $1`, check.ID); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `DELETE FROM rejection_runs WHERE check_id = $1`, check.ID)
	return err
}

func summarizeRejectionTender(docs []rejectionDocView, scopedContent string) rejectionDocView {
	switch len(docs) {
	case 0:
		return rejectionDocView{}
	case 1:
		doc := docs[0]
		doc.ID = rejectionTenderID
		if docs[0].ID == legacyRejectionTenderID {
			doc.ID = legacyRejectionTenderID
		}
		if scopedContent != "" {
			doc.Content = scopedContent
		}
		return doc
	default:
		if scopedContent == "" {
			scopedContent = combinedTenderContent(docs)
		}
		return rejectionDocView{ID: rejectionTenderID, FileName: fmt.Sprintf("%d 份招标文件", len(docs)),
			Content: scopedContent, Source: docs[0].Source}
	}
}

func (h *Rejection) importRejectionTender(ctx context.Context, tenant, project uuid.UUID, selections []rejectionDocumentSelection,
	source, scopedContent, items string,
) (int, int, error) {
	added, skipped := 0, 0
	err := h.mutateRejectionWorkspace(ctx, tenant, project, true, func(tx pgx.Tx, check store.RejectionCheck, mutation *rejectionTenderMutation) error {
		old, err := h.readTenderManifestForUpdate(ctx, tx, check)
		if err != nil {
			return err
		}

		next := rejectionTenderManifest{}
		docs := []rejectionDocView{}
		if source == "upload" {
			docs, err = h.readTenderSources(ctx, check, old)
			if err != nil {
				return err
			}
			next.Sources = append(next.Sources, old.Sources...)
		}

		seen := make(map[[2]string]bool, len(docs)+len(selections))
		for _, doc := range docs {
			body := strings.TrimSpace(doc.Content)
			if body == "" {
				return fmt.Errorf("招标文件 %s 的已有正文为空", doc.FileName)
			}
			seen[[2]string{doc.FileName, filenameDigest(body)}] = true
		}
		for _, selection := range selections {
			key := [2]string{selection.name, filenameDigest(selection.markdown)}
			if source == "upload" && seen[key] {
				skipped++
				continue
			}
			entry := rejectionTenderSource{ID: "tender-" + uuid.NewString(), FileName: selection.name, Source: source}
			if err := mutation.write(h.tenderSourcePath(check, entry), selection.markdown); err != nil {
				return err
			}
			next.Sources = append(next.Sources, entry)
			docs = append(docs, rejectionDocView{ID: entry.ID, FileName: entry.FileName, Content: selection.markdown, Source: source})
			seen[key] = true
			added++
		}
		if added == 0 {
			return nil
		}

		if scopedContent != "" && scopedContent != combinedTenderContent(docs) {
			key := uuid.New()
			if err := mutation.write(h.scopedTenderPath(check, key), scopedContent); err != nil {
				return err
			}
			next.ScopedKey = &key
		}
		h.retireTenderFiles(check, old, next, mutation)
		return h.saveTenderManifest(ctx, tx, check, next, summarizeRejectionTender(docs, scopedContent), items)
	})
	return added, skipped, err
}

func (h *Rejection) removeRejectionTender(ctx context.Context, tenant, project uuid.UUID, documentID string) error {
	return h.mutateRejectionWorkspace(ctx, tenant, project, false, func(tx pgx.Tx, check store.RejectionCheck, mutation *rejectionTenderMutation) error {
		old, err := h.readTenderManifestForUpdate(ctx, tx, check)
		if err != nil {
			return err
		}
		next := rejectionTenderManifest{}
		for _, source := range old.Sources {
			if documentID != "" && documentID != rejectionTenderID && source.ID != documentID {
				next.Sources = append(next.Sources, source)
			}
		}
		if len(next.Sources) == len(old.Sources) {
			return nil
		}
		docs, err := h.readTenderSources(ctx, check, next)
		if err != nil {
			return err
		}
		h.retireTenderFiles(check, old, next, mutation)
		return h.saveTenderManifest(ctx, tx, check, next, summarizeRejectionTender(docs, ""), "")
	})
}

func (h *Rejection) importRejectionTenderFromPlan(c echo.Context, tenant, project uuid.UUID) error {
	ctx := c.Request().Context()
	tenantID, projectID := tenant.String(), project.String()
	markdown, err := h.planSvc.ReadTenderMarkdown(ctx, tenantID, projectID)
	if errors.Is(err, service.ErrTenderNotFound) || (err == nil && strings.TrimSpace(markdown) == "") {
		return httpx.Fail(c, "MISSING_TENDER", "技术方案中还没有导入招标文件")
	}
	if err != nil {
		return httpx.Internal(err)
	}
	state, err := h.planSvc.LoadState(ctx, tenantID, projectID)
	if err != nil {
		return httpx.Internal(err)
	}
	selections := make([]rejectionDocumentSelection, 0, len(state.TenderFiles))
	for _, file := range state.TenderFiles {
		body, err := h.planSvc.ReadTenderSourceMarkdown(ctx, tenantID, projectID, file.ID)
		if err != nil {
			return httpx.Internal(fmt.Errorf("读取技术方案招标文件 %s: %w", file.FileName, err))
		}
		selections = append(selections, rejectionDocumentSelection{file.FileName, strings.TrimSpace(body)})
	}
	if len(selections) == 0 {
		selections = append(selections, rejectionDocumentSelection{firstNonEmpty(state.TenderFileName, "招标文件.md"), strings.TrimSpace(markdown)})
	}
	var items string
	if discarded, ok := state.BidAnalysisTasks["discardedBids"].(map[string]any); ok && discarded["status"] == "success" {
		items, _ = discarded["content"].(string)
	}
	if _, _, err := h.importRejectionTender(ctx, tenant, project, selections, "technical-plan", markdown, strings.TrimSpace(items)); err != nil {
		return httpx.Internal(err)
	}
	return httpx.OK(c, map[string]any{"success": true, "message": "已从技术方案读取招标文件"})
}
