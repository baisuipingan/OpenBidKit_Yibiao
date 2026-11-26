package content

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/patrick/yibiao-web/internal/service/artifact"
	"github.com/patrick/yibiao-web/internal/service/storage"
)

const originalOutlineHashFile = "original-plan-outline.sha256"

type originalRestorationTarget struct {
	NodeID      string `json:"node_id"`
	Title       string `json:"title"`
	Path        string `json:"path"`
	Description string `json:"description"`
	Level       int    `json:"level"`
}

func originalRestorationTargets(sections []Section) []byte {
	targets := make([]originalRestorationTarget, 0, len(sections))
	for _, section := range sections {
		targets = append(targets, originalRestorationTarget{
			NodeID: section.NodeID, Title: section.Title, Path: section.Path,
			Description: section.Description, Level: section.Level,
		})
	}
	raw, _ := json.MarshalIndent(targets, "", "  ")
	return raw
}

// OriginalRestorationOutlineHash identifies the full outline used to reuse source ranges.
func OriginalRestorationOutlineHash(sections []Section) string {
	return storage.HashBytes(originalRestorationTargets(sections))
}

func readOriginalRestorationTargets(root *os.Root) ([]Section, string, error) {
	hash, err := root.ReadFile(originalOutlineHashFile)
	if os.IsNotExist(err) {
		return nil, "", nil // Workspaces created before full-outline restoration.
	}
	if err != nil {
		return nil, "", err
	}
	raw, err := root.ReadFile(originalTargetsFile)
	if err != nil {
		return nil, "", err
	}
	if storage.HashBytes(raw) != string(hash) {
		return nil, "", errors.New("原方案还原目录的工作区副本已变更")
	}
	var targets []originalRestorationTarget
	if err := json.Unmarshal(raw, &targets); err != nil {
		return nil, "", err
	}
	sections := make([]Section, 0, len(targets))
	for _, target := range targets {
		sections = append(sections, Section{
			NodeID: target.NodeID, Title: target.Title, Path: target.Path,
			Description: target.Description, Level: target.Level,
		})
	}
	return sections, string(hash), nil
}

func originalRestorationAsset(sourceHash, outlineHash string) string {
	return RestoredOriginalDirectory + "/outline-" + sourceHash + "-" + outlineHash + ".json"
}

func (restoration *validatedOriginalRestoration) assignmentResponse() originalRestorationResponse {
	response := originalRestorationResponse{
		Assignments: make([]originalAssignment, 0, len(restoration.Sections)),
		Unassigned:  restoration.Unassigned,
	}
	for _, section := range restoration.Sections {
		response.Assignments = append(response.Assignments, originalAssignment{
			NodeID: section.NodeID, SourceRanges: section.SourceRanges, HeadingLines: section.HeadingLines,
		})
	}
	return response
}

func (r *Runner) loadOriginalRestorationCache(ctx context.Context, opts StartOptions, sections []Section, sourceHash, outlineHash string) (*validatedOriginalRestoration, error) {
	scope := storage.Scope{TenantID: opts.TenantID, ProjectID: opts.ProjectID}
	reader, _, err := r.artifacts.Get(ctx, scope, originalRestorationAsset(sourceHash, outlineHash), 0)
	if errors.Is(err, artifact.ErrAssetNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取已保存的原方案还原结果失败：%w", err)
	}
	defer reader.Close()

	var saved validatedOriginalRestoration
	if err := json.NewDecoder(reader).Decode(&saved); err != nil {
		return nil, fmt.Errorf("已保存的原方案还原结果无法读取：%w", err)
	}
	if saved.OutlineHash != outlineHash || saved.Stats.SourceHash != sourceHash {
		return nil, errors.New("已保存的原方案还原结果与当前原方案或目录不一致")
	}
	raw, err := json.Marshal(saved.assignmentResponse())
	if err != nil {
		return nil, err
	}
	restoration, err := validateOriginalRestoration(opts.OriginalPlan, raw, sections)
	if err != nil {
		return nil, fmt.Errorf("已保存的原方案范围无法复用：%w", err)
	}
	restoration.OutlineHash = outlineHash
	return restoration, nil
}
