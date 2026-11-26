package handler

import (
	"context"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/patrick/yibiao-web/internal/service/knowledge"
	"github.com/patrick/yibiao-web/internal/store"
)

func (h *Knowledge) startKnowledgeDocument(tenant, docID uuid.UUID, owner, project string) bool {
	if _, active := h.active.LoadOrStore(docID, struct{}{}); active {
		return false
	}
	go func() {
		defer h.active.Delete(docID)
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		doc, err := h.q.GetKnowledgeDocument(ctx, store.GetKnowledgeDocumentParams{TenantID: tenant, DocumentID: docID})
		if err != nil || doc.Status == knowledge.StatusReady {
			return
		}
		if doc.MarkdownAssetID == nil {
			if err := h.svc.ParseOriginal(ctx, doc, owner); err != nil {
				h.failKnowledgeDocument(doc, "解析失败，可重试", err)
				return
			}
		}
		if h.extract == nil || h.settings == nil {
			return
		}
		provider, model, err := h.settings.Provider(ctx, tenant.String())
		if err != nil {
			if err := h.q.UpdateDocumentStatus(ctx, store.UpdateDocumentStatusParams{
				DocumentID: docID, TenantID: tenant, Status: knowledge.StatusAwaitingExtraction,
				Progress: 40, Message: "已解析，配置文本模型后可提炼",
			}); err != nil {
				h.failKnowledgeDocument(doc, "准备提炼失败，可重试", err)
			}
			return
		}
		if err := h.q.UpdateDocumentStatus(ctx, store.UpdateDocumentStatusParams{
			DocumentID: docID, TenantID: tenant, Status: knowledge.StatusAnalyzing,
			Progress: 40, Message: "正在提炼知识",
		}); err != nil {
			h.failKnowledgeDocument(doc, "准备提炼失败，可重试", err)
			return
		}
		if _, err := h.extract.Analyze(ctx, knowledge.AnalyzeOptions{
			TenantID: tenant.String(), ProjectID: project, OwnerID: owner, DocumentID: docID.String(), Provider: provider, Model: model,
		}); err != nil {
			h.failKnowledgeDocument(doc, "提炼失败，可重试", err)
		}
	}()
	return true
}

func (h *Knowledge) failKnowledgeDocument(doc store.KnowledgeDocument, message string, cause error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := h.q.UpdateDocumentStatus(ctx, store.UpdateDocumentStatusParams{
		DocumentID: doc.DocumentID, TenantID: doc.TenantID, Status: knowledge.StatusError,
		Message: message, Error: pgtype.Text{String: cause.Error(), Valid: true},
	}); err != nil {
		slog.Warn("记录知识库文档失败状态失败", "document_id", doc.DocumentID, "error", err)
	}
}
