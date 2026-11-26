package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/patrick/yibiao-web/internal/service/artifact"
	"github.com/patrick/yibiao-web/internal/service/duplicate"
	"github.com/patrick/yibiao-web/internal/service/storage"
	"github.com/patrick/yibiao-web/internal/service/upload"
	"github.com/patrick/yibiao-web/internal/store"
)

const duplicateAssetPrefix = "duplicate://"

type fileSelection struct {
	ID         string `json:"id"`
	Name       string `json:"file_name"`
	Path       string `json:"file_path"`
	Extension  string `json:"extension"`
	Size       int64  `json:"size"`
	ModifiedAt string `json:"modified_at"`
}

type fileSelections struct {
	TenderFile  *fileSelection  `json:"tenderFile,omitempty"`
	TenderFiles []fileSelection `json:"tenderFiles"`
	BidFiles    []fileSelection `json:"bidFiles"`
	Step        string          `json:"step,omitempty"`
	ActiveTab   string          `json:"activeAnalysisTab,omitempty"`
	Signature   string          `json:"signature,omitempty"`
}

func (h *Duplicate) loadFiles(ctx context.Context, check store.DuplicateCheck) (fileSelections, error) {
	var raw []byte
	var files fileSelections
	err := h.pool.QueryRow(ctx, "SELECT file_selections FROM duplicate_checks WHERE id = $1", check.ID).Scan(&raw)
	if err != nil {
		return files, err
	}
	if err := json.Unmarshal(raw, &files); err != nil {
		return files, err
	}
	if files.TenderFiles == nil {
		files.TenderFiles = legacySelections(check.TenderFileNames)
	}
	if files.BidFiles == nil {
		files.BidFiles = legacySelections(check.BidFileNames)
	}
	return files, nil
}

func legacySelections(names []string) []fileSelection {
	out := make([]fileSelection, 0, len(names))
	for _, name := range names {
		out = append(out, fileSelection{ID: name, Name: name, Extension: strings.ToLower(filepath.Ext(name))})
	}
	return out
}

func (h *Duplicate) persistFiles(ctx context.Context, owner upload.Owner, projectID uuid.UUID, request *fileSelections, existing fileSelections) error {
	if len(request.TenderFiles) == 0 && request.TenderFile != nil {
		request.TenderFiles = []fileSelection{*request.TenderFile}
	}
	request.TenderFile = nil
	known := make(map[string]fileSelection)
	for _, file := range append(existing.TenderFiles, existing.BidFiles...) {
		known[file.ID] = file
	}
	seen := make(map[string]bool)
	persist := func(list []fileSelection) ([]fileSelection, error) {
		out := make([]fileSelection, 0, len(list))
		for _, file := range list {
			if seen[file.Path] && file.Path != "" {
				continue
			}
			seen[file.Path] = true
			if saved, ok := known[file.ID]; ok && file.Path == saved.Path {
				out = append(out, saved)
				continue
			}
			real, err := h.uploads.Resolve(owner, file.Path)
			if err != nil {
				return nil, fmt.Errorf("无法读取 %s: %w", file.Name, err)
			}
			ext := strings.ToLower(filepath.Ext(real))
			switch ext {
			case ".docx", ".doc", ".wps", ".pdf", ".md", ".markdown", ".txt", ".xls", ".xlsx":
			default:
				return nil, fmt.Errorf("不支持 %s 格式", ext)
			}
			source, err := os.Open(real)
			if err != nil {
				return nil, err
			}
			name := filepath.Base(real)
			if filepath.Base(file.Name) == file.Name && strings.EqualFold(filepath.Ext(file.Name), ext) {
				name = file.Name
			}
			id := uuid.NewString()
			stored, err := h.assets.Put(ctx, artifact.PutRequest{
				Scope:   storage.Scope{TenantID: owner.TenantID, ProjectID: projectID.String()},
				OwnerID: owner.UserID, Name: "duplicate-source/" + id + "/" + name, Kind: artifact.KindAttachment,
				Source: "upload", Content: source,
			})
			source.Close()
			if err != nil {
				return nil, err
			}
			out = append(out, fileSelection{ID: id, Name: name, Path: duplicateAssetPrefix + stored.ID, Extension: ext,
				Size: stored.SizeBytes, ModifiedAt: firstNonEmptyStr(file.ModifiedAt, stored.CreatedAt.Format(time.RFC3339))})
		}
		return out, nil
	}
	var err error
	request.TenderFiles, err = persist(request.TenderFiles)
	if err != nil {
		return err
	}
	request.BidFiles, err = persist(request.BidFiles)
	return err
}

func sameFileIDs(a, b []fileSelection) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].ID != b[i].ID {
			return false
		}
	}
	return true
}

func (h *Duplicate) updateFiles(ctx context.Context, scope store.GetDuplicateCheckParams, next, old fileSelections) error {
	changed := !sameFileIDs(next.BidFiles, old.BidFiles) || !sameFileIDs(next.TenderFiles, old.TenderFiles)
	if !changed && old.Signature != "" {
		next.Signature = old.Signature
	}
	if changed || next.Signature == "" {
		next.Signature = uuid.NewString()
	}
	names := func(selections []fileSelection) []string {
		out := make([]string, 0, len(selections))
		for _, selectFile := range selections {
			out = append(out, selectFile.Name)
		}
		return out
	}
	next.Step = firstNonEmptyStr(next.Step, "upload")
	next.ActiveTab = firstNonEmptyStr(next.ActiveTab, "metadata")
	raw, err := json.Marshal(next)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, h.pool, func(tx pgx.Tx) error {
		var id uuid.UUID
		err := tx.QueryRow(ctx, `
INSERT INTO duplicate_checks (tenant_id, project_id, tender_file_names, bid_file_names, step, active_tab, file_selections)
VALUES ($1, $2, $3, $4, $5, $6, $7)
ON CONFLICT (tenant_id, project_id) DO UPDATE
SET tender_file_names = EXCLUDED.tender_file_names, bid_file_names = EXCLUDED.bid_file_names, step = EXCLUDED.step,
    active_tab = EXCLUDED.active_tab, file_selections = EXCLUDED.file_selections, updated_at = now()
RETURNING id`, scope.TenantID, scope.ProjectID, names(next.TenderFiles), names(next.BidFiles),
			next.Step, next.ActiveTab, raw).Scan(&id)
		if err != nil || !changed {
			return err
		}
		if _, err := tx.Exec(ctx, "DELETE FROM duplicate_analyses WHERE check_id = $1", id); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, "DELETE FROM duplicate_sentences WHERE check_id = $1", id)
		return err
	})
}

func (h *Duplicate) analyzeDocuments(ctx context.Context, check store.DuplicateCheck, files fileSelections) error {
	root, err := os.MkdirTemp("", "yibiao-duplicate-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(root)
	references := make(map[string]bool)
	documents := make(map[string][]duplicate.SourceFile, 2)
	for _, source := range []struct {
		role  string
		files []fileSelection
	}{
		{"tender", files.TenderFiles}, {"bid", files.BidFiles},
	} {
		inputs := make([]duplicate.SourceFile, 0, len(source.files))
		for _, file := range source.files {
			id, ok := strings.CutPrefix(file.Path, duplicateAssetPrefix)
			if !ok {
				return fmt.Errorf("请重新上传历史文件 %s", file.Name)
			}
			reader, asset, err := h.assets.GetByID(ctx, check.TenantID.String(), id)
			if err != nil {
				return fmt.Errorf("读取 %s: %w", file.Name, err)
			}
			if asset.Scope.ProjectID != check.ProjectID.String() {
				reader.Close()
				return fmt.Errorf("文件不属于当前项目")
			}
			path := filepath.Join(root, file.ID+file.Extension)
			err = writeDuplicateInput(path, reader)
			reader.Close()
			if err != nil {
				return err
			}
			inputs = append(inputs, duplicate.SourceFile{ID: file.ID, Path: path, Name: file.Name, ModifiedAt: file.ModifiedAt})
		}
		var tenderReferences map[string]bool
		if source.role == "tender" {
			tenderReferences = references
		}
		if _, err := h.svc.ParseAndStore(ctx, check.ID, source.role, inputs, tenderReferences); err != nil {
			return err
		}
		documents[source.role] = inputs
	}
	return h.svc.Analyze(ctx, duplicate.AnalyzeOptions{
		TenantID: check.TenantID.String(), ProjectID: check.ProjectID.String(), TenderReferences: references,
		TenderFiles: documents["tender"], BidFiles: documents["bid"],
	})
}

func writeDuplicateInput(path string, input io.Reader) error {
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(file, input)
	closeErr := file.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}

func (h *Duplicate) recordFailure(ctx context.Context, checkID uuid.UUID, cause error) {
	for _, dimension := range []string{duplicate.DimMetadata, duplicate.DimOutline, duplicate.DimContent, duplicate.DimImage} {
		_, _ = h.q.UpsertDuplicateAnalysis(ctx, store.UpsertDuplicateAnalysisParams{
			CheckID: checkID, Dimension: dimension, Status: duplicate.StatusError, Progress: 100,
			Message: "查重分析失败", Error: pgtype.Text{String: cause.Error(), Valid: true}, Detail: []byte("{}"),
		})
	}
}
