// Package content 实现技术方案正文生成。
// 新任务逐节生成受限 HTML，Markdown 工作区沿用原格式续跑。
package content

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/patrick/yibiao-web/internal/service/agent"
	"github.com/patrick/yibiao-web/internal/service/artifact"
	"github.com/patrick/yibiao-web/internal/service/imageplan"
	"github.com/patrick/yibiao-web/internal/service/storage"
	"github.com/patrick/yibiao-web/internal/service/textutil"
)

// 文件名约定。
const (
	// ManifestFile 是生成清单（记录每节状态）
	ManifestFile = "content-manifest.json"
	// SectionsDir 存放各节正文
	SectionsDir = "sections"
)

// Section 是一个待生成的正文小节。
type Section struct {
	// NodeID 对应目录节点的稳定 ID
	NodeID string `json:"nodeId"`
	// Title 章节标题
	Title string `json:"title"`
	// Path 完整路径（如「第一章 > 1.1 项目背景」）
	Path string `json:"path"`
	// Description 本章要写什么（来自目录）
	Description string `json:"description"`
	// TargetWords 目标字数
	TargetWords int `json:"targetWords"`
	// Level 层级
	Level int `json:"level"`

	// KnowledgeRefs 知识库参考素材。
	//
	// 来源：目录节点上挂的 knowledge_item_ids（用户手动关联），
	// 或系统自动匹配（按章节标题检索知识库）。
	//
	// 为什么要给参考素材：让 Agent 有"本单位真实做过什么"的依据，
	// 而不是全靠编 —— 这是知识库存在的全部意义。
	KnowledgeRefs []KnowledgeRef `json:"knowledgeRefs,omitempty"`
	TablePlan     string         `json:"-"`
}

// KnowledgeRef 是一条知识库参考素材。
type KnowledgeRef struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Resume  string `json:"resume"`
	Content string `json:"content"`
	// Source 来源文件名（让 Agent 知道出处）
	Source string `json:"source,omitempty"`
	File   string `json:"file,omitempty"`
}

// Manifest 是生成清单。
type Manifest struct {
	TaskID           string     `json:"taskId"`
	OriginalPlanHash string     `json:"originalPlanHash,omitempty"`
	BodyFormat       BodyFormat `json:"bodyFormat,omitempty"`
	// Generated 每节的生成状态
	Generated []SectionState `json:"generated"`
	// TotalWords 已完成小节的总字数
	TotalWords int    `json:"totalWords"`
	UpdatedAt  string `json:"updatedAt"`
}

// SectionState 是单节状态。
type SectionState struct {
	NodeID string `json:"nodeId"`
	Title  string `json:"title"`
	File   string `json:"file"`
	// Path 是相对工作区的完整路径（Agent 写入时会填）
	Path   string `json:"path,omitempty"`
	Words  int    `json:"words"`
	Status string `json:"status"` // pending | running | done | error
	Error  string `json:"error,omitempty"`
}

// Runner 编排正文生成。
type Runner struct {
	// onContentDone 正文产物入库后的回调（用于写进节点正文）。
	onContentDone func(ctx context.Context, tenantID, projectID, taskID string, agentFailure, saveFailure error, restoration *OriginalRestorationStats) (publish func(), err error)

	agentSvc  *agent.Service
	artifacts *artifact.Service
	log       *slog.Logger
}

// NewRunner 创建编排器。
func NewRunner(agentSvc *agent.Service, artifacts *artifact.Service, log *slog.Logger) *Runner {
	return &Runner{agentSvc: agentSvc, artifacts: artifacts, log: log}
}

// StartOptions 是启动参数。
type StartOptions struct {
	TenantID  string
	ProjectID string
	OwnerID   string
	// TenderMarkdownPath 招标文件（Agent 要读它对齐要求）
	TenderMarkdownPath string
	OriginalPlan       []byte
	Provider           agent.Provider
	Model              agent.ModelConfig
	ToolDecls          []any
	// Sections 待生成的小节列表（来自目录树的叶子节点）
	Sections []Section
	// KnowledgeFiles holds the original sources and catalog chosen for this run.
	KnowledgeFiles map[string][]byte
	// RestorationSections covers all technical outline leaves for the original plan.
	RestorationSections []Section
	// GlobalFacts 全局事实（人员、金额、型号等，保证全文一致）
	GlobalFacts     string
	GlobalFactsMode string
	// MinWords 全文字数下限（0 表示不限）
	MinWords              int
	ImagePlan             *imageplan.Plan
	HTMLImageTypes        string
	CheckHTMLFigureLayout bool
	TableRequirement      string

	// Resume 恢复参数（nil 表示全新任务）。
	//
	// **恢复的语义**：复用旧工作区，跳过已完成的小节。
	// 不依赖 sidecar 会话（重启后已失效），只看磁盘上的 manifest。
	Resume *ResumeState

	Planning    *PlanningOptions
	OnPlanning  func(context.Context, string, int, map[string]SectionPlanState, *imageplan.Plan, string) error
	OnRestoring func(context.Context, string, bool) error
	OnSaving    func(context.Context, string)

	OnEvent func(agent.TaskEvent)
	// OnProgress 工作区小节进度回调（增量，可在整任务完成前多次触发）。
	OnProgress     func(ProgressSnapshot)
	OnPaused       func(context.Context, ProgressSnapshot) error
	OnWordRepair   func(context.Context, string, ProgressSnapshot) error
	OnAudit        func(context.Context, string, ProgressSnapshot) error
	OnTableCleanup func(context.Context, string, ProgressSnapshot) error
	OnLayout       func(context.Context, string, ProgressSnapshot) error
	// Ready closes when the caller has stored the initial task state.
	Ready <-chan struct{}
}

// ProgressSnapshot 是正文生成中的增量进度。
type ProgressSnapshot struct {
	TaskID      string
	DoneCount   int
	TotalCount  int
	Progress    int
	Sections    map[string]any
	Completed   map[string]string
	Restoration *OriginalRestorationStats
}

// ResumeState 是恢复状态。
type ResumeState struct {
	// TaskID 旧任务 ID
	TaskID string
	// WorkspaceDir 旧工作区绝对路径
	WorkspaceDir string
	BodyFormat   BodyFormat
	SectionFiles map[string]string
	// Completed 已完成的小节（nodeId）
	Completed map[string]bool
	// CompletedCount 已完成数量（用于日志与进度显示）
	CompletedCount int
	FinalizeOnly   bool
}

// Start 启动正文生成任务。
//
// 正文在同一个任务内分批生成。每节写完即落盘，供暂停或失败后续写。
func (r *Runner) Start(ctx context.Context, opts StartOptions) (*Result, error) {
	if len(opts.Sections) == 0 {
		return nil, fmt.Errorf("没有待生成的正文小节")
	}

	pending := make([]Section, 0, len(opts.Sections))
	for _, section := range opts.Sections {
		if opts.Resume == nil || !opts.Resume.Completed[section.NodeID] {
			pending = append(pending, section)
		}
	}
	format := BodyFormatHTML
	var sectionFiles map[string]string
	if opts.Resume != nil {
		format = opts.Resume.BodyFormat
		sectionFiles = opts.Resume.SectionFiles
	}
	knowledge, err := prepareKnowledgeSnapshot(opts, pending)
	if err != nil {
		return nil, err
	}
	var originalHash string
	var originalRanges string
	var outlineHash string
	restorationSections := opts.Sections
	if len(opts.RestorationSections) > 0 {
		restorationSections = opts.RestorationSections
		outlineHash = OriginalRestorationOutlineHash(restorationSections)
	}
	hasOriginalImages := len(originalImageReferences(string(opts.OriginalPlan))) > 0
	if len(opts.OriginalPlan) > 0 {
		originalHash = storage.HashBytes(opts.OriginalPlan)
		originalRanges = formatOriginalPlanRanges(opts.OriginalPlan, restorationSections)
	}
	promptOptions := PromptOptions{
		BodyFormat:        format,
		SectionFiles:      sectionFiles,
		TenderFile:        "tender.md",
		HasOriginalPlan:   len(opts.OriginalPlan) > 0,
		HasOriginalRanges: originalRanges != "",
		HasOriginalImages: hasOriginalImages,
		HasKnowledge:      knowledge.FileHashes[KnowledgeCatalogFile] != "",
		Sections:          pending,
		GlobalFacts:       opts.GlobalFacts,
		GlobalFactsMode:   opts.GlobalFactsMode,
		MinWords:          opts.MinWords,
		TableRequirement:  opts.TableRequirement,
		// 恢复时告诉 Agent 哪些已经完成，让它跳过
		CompletedSections: completedSectionList(opts.Resume),
	}

	// 预置清单文件，让 Agent 有明确的进度记录位置。
	//
	// 恢复时不重写清单（prepareInputs 会跳过已存在文件），
	// 但仍要在内存里标记已完成状态，供 Prompt 使用。
	manifest := &Manifest{
		BodyFormat:       format,
		OriginalPlanHash: originalHash,
		Generated:        make([]SectionState, 0, len(opts.Sections)),
		UpdatedAt:        time.Now().Format(time.RFC3339),
	}
	for _, s := range opts.Sections {
		status := "pending"
		if opts.Resume != nil && opts.Resume.Completed[s.NodeID] {
			status = "done"
		}
		manifest.Generated = append(manifest.Generated, SectionState{
			NodeID: s.NodeID,
			Title:  s.Title,
			File:   expectedSectionFile(s, format, sectionFiles),
			Status: status,
		})
	}
	manifestJSON, _ := json.MarshalIndent(manifest, "", "  ")
	prepareContent := map[string][]byte{ManifestFile: manifestJSON}
	if opts.Resume == nil {
		for name, data := range opts.KnowledgeFiles {
			prepareContent[name] = data
		}
		if len(knowledge.FileHashes) > 0 || len(knowledge.Chapters) > 0 {
			prepareContent[knowledgeSnapshotFile], err = json.Marshal(knowledge)
			if err != nil {
				return nil, err
			}
		}
	}
	stages := make([]agent.Stage, 0, 2)
	validators := map[string]agent.StageValidator{}
	preparers := make(map[string]agent.StagePreparer)
	var restoration atomic.Pointer[validatedOriginalRestoration]
	var restoring atomic.Bool
	var filterProgress func([]SectionProgress) int
	if hasOriginalImages {
		filterProgress = func(items []SectionProgress) int {
			done, _ := protectOriginalImageProgress(items, restoration.Load())
			return done
		}
	}
	if len(opts.OriginalPlan) > 0 {
		prepareContent[originalPlanFile] = opts.OriginalPlan
		if originalRanges != "" {
			prepareContent[originalPlanRangesFile] = []byte(originalRanges)
		}
		prepareContent[originalNumberedFile] = numberedOriginalPlan(opts.OriginalPlan)
		prepareContent[originalTargetsFile] = originalRestorationTargets(restorationSections)
		if outlineHash != "" {
			prepareContent[originalOutlineHashFile] = []byte(outlineHash)
		}
		if opts.Resume != nil {
			// Recreate the saved input files from the source and validated assignments.
			if saved, err := saveOriginalRestoration(opts.Resume.WorkspaceDir, opts.OriginalPlan, restorationSections, outlineHash); err == nil {
				restoration.Store(saved)
			}
		} else if outlineHash != "" {
			saved, err := r.loadOriginalRestorationCache(ctx, opts, restorationSections, originalHash, outlineHash)
			if err != nil {
				return nil, err
			}
			if saved != nil {
				prepareContent[originalRestorationResult], _ = json.Marshal(saved.assignmentResponse())
				prepareContent[restoredOriginalIndex], _ = json.MarshalIndent(saved, "", "  ")
				for _, section := range saved.Sections {
					prepareContent[section.File] = []byte(section.Body)
				}
				restoration.Store(saved)
			}
		}
		if restoration.Load() == nil && len(pending) > 0 {
			restoring.Store(true)
			prepareOriginalRestorationViews(prepareContent, opts.OriginalPlan)
			stages = append(stages, agent.Stage{
				ID: originalRestorationStage, Prompt: originalRestorationPrompt,
				Tools:      []string{"read", "write", "edit", "grep", "ls", "find"},
				OutputFile: originalRestorationResult, MaxRetries: 1,
			})
			if opts.OnRestoring != nil {
				preparers[originalRestorationStage] = func(ctx context.Context, directory, _ string, _ *agent.StageAnswer) (agent.StagePreparation, error) {
					if opts.Ready != nil {
						select {
						case <-opts.Ready:
						case <-ctx.Done():
							return agent.StagePreparation{}, ctx.Err()
						}
					}
					return agent.StagePreparation{}, opts.OnRestoring(ctx, filepath.Base(directory), false)
				}
			}
			validators[originalRestorationStage] = func(ctx context.Context, workspace string) error {
				if err := ctx.Err(); err != nil {
					return err
				}
				saved, err := saveOriginalRestoration(workspace, opts.OriginalPlan, restorationSections, outlineHash)
				if err != nil {
					return err
				}
				restoration.Store(saved)
				if opts.OnRestoring != nil {
					if err := opts.OnRestoring(ctx, filepath.Base(workspace), true); err != nil {
						return err
					}
				}
				restoring.Store(false)
				return nil
			}
		}
	}

	var progressMu sync.Mutex
	finished := false
	stopProgress := func() {
		progressMu.Lock()
		finished = true
		progressMu.Unlock()
	}
	waitReady := func() {
		if opts.Ready != nil {
			<-opts.Ready
		}
	}
	var onPause func(context.Context, string, string) error
	if opts.OnPaused != nil {
		onPause = func(ctx context.Context, workspaceDir, taskID string) error {
			waitReady()
			stopProgress()
			snapshot := snapshotProgress(taskID, workspaceDir, opts.Sections, format, filterProgress)
			if saved := restoration.Load(); saved != nil {
				snapshot.Restoration = &saved.Stats
			}
			return opts.OnPaused(ctx, snapshot)
		}
	}
	finalize := func(cctx context.Context, workspaceDir, taskID string, agentFailure error) (func(), error) {
		waitReady()
		stopProgress()
		succeeded := agentFailure == nil
		var stats *OriginalRestorationStats
		finish := func(saveFailure error) (func(), error) {
			var publish func()
			if r.onContentDone != nil {
				var err error
				publish, err = r.onContentDone(cctx, opts.TenantID, opts.ProjectID, taskID, agentFailure, saveFailure, stats)
				saveFailure = errors.Join(saveFailure, err)
			}
			if saveFailure != nil && succeeded {
				saveFailure = fmt.Errorf("%w: %w", agent.ErrCommitDeferred, saveFailure)
			}
			return publish, saveFailure
		}
		include := []string{ManifestFile}
		saved := restoration.Load()
		if succeeded {
			if err := os.WriteFile(filepath.Join(workspaceDir, finalizationReadyFile), nil, 0o600); err != nil {
				return finish(fmt.Errorf("记录正文保存断点失败：%w", err))
			}
			if opts.OnSaving != nil {
				opts.OnSaving(cctx, taskID)
			}
			files, err := contentFilesForSave(workspaceDir, opts.Sections, format, hasOriginalImages, saved)
			if err != nil {
				return finish(err)
			}
			include = append(include, files...)
		}
		var materialFiles []string
		var assetNames map[string]string
		scope := storage.Scope{TenantID: opts.TenantID, ProjectID: opts.ProjectID}
		if !succeeded && !hasOriginalImages {
			include = append(include, SectionsDir+"/**")
		} else if !succeeded && saved != nil {
			if err := VerifyOriginalImageAssets(cctx, r.artifacts, scope, opts.OriginalPlan); err == nil {
				files, err := retainPartialOriginalImageSections(workspaceDir, opts.Sections, format, saved)
				if err == nil {
					include = files
					assetNames = map[string]string{partialOriginalImageManifest: ManifestFile}
				} else {
					r.log.Warn("保留通过原图校验的正文小节失败", "task_id", taskID, "error", err)
				}
			} else {
				r.log.Warn("生成失败后的原方案图片校验未通过", "task_id", taskID, "error", err)
			}
		}
		if saved != nil {
			root, err := os.OpenRoot(workspaceDir)
			if err != nil {
				return finish(err)
			}
			err = writeOriginalRestoration(root, saved)
			root.Close()
			if err != nil {
				return finish(fmt.Errorf("保存原方案还原产物失败：%w", err))
			}
			materialFiles = append(materialFiles, restoredOriginalIndex)
			if saved.OutlineHash != "" {
				materialFiles = append(materialFiles, originalRestorationAsset(saved.Stats.SourceHash, saved.OutlineHash))
			}
			for _, material := range saved.Sections {
				materialFiles = append(materialFiles, material.File)
			}
			include = append(include, materialFiles...)
			stats = &saved.Stats
		}
		result, err := r.artifacts.CommitWorkspace(cctx, scope, opts.OwnerID, workspaceDir, artifact.CommitRules{
			TaskID:        taskID,
			Kind:          artifact.KindContent,
			Include:       include,
			AssetNames:    assetNames,
			MaxTotalBytes: 100 << 20,
			Source:        "agent",
		})
		if err != nil {
			return finish(fmt.Errorf("提交正文产物失败：%w", err))
		}
		savedNames := make(map[string]bool, len(result.Assets))
		for _, asset := range result.Assets {
			savedNames[asset.Name] = true
		}
		if succeeded {
			for _, file := range include {
				if !savedNames[file] {
					for _, skip := range result.Skipped {
						if skip.Path == file {
							return finish(fmt.Errorf("保存正文文件 %s 失败：%s", file, skip.Reason))
						}
					}
					return finish(fmt.Errorf("正文产物未完整保存，缺少 %s", file))
				}
			}
		} else if stats != nil {
			for _, name := range materialFiles {
				if !savedNames[name] {
					r.log.Warn("原方案还原产物未完整入库", "task_id", taskID, "file", name)
					stats = nil
					break
				}
			}
		}
		r.log.Info("正文产物已入库",
			slog.String("task_id", taskID),
			slog.Int("count", len(result.Assets)),
			slog.Int64("bytes", result.TotalBytes),
		)

		return finish(nil)
	}

	const generateStageID = "generate-content"
	var planned atomic.Bool
	planned.Store(true)
	stages, prepareWriting, err := addContentPlanning(opts, pending, prepareContent, stages, validators, preparers, &planned)
	if err != nil {
		return nil, err
	}
	writingTools := append([]string{"read", "write", "edit", "bash", "grep", "ls", "find"}, toolNames(opts.ToolDecls)...)
	for index, batch := range writingBatches(pending) {
		stageID := generateStageID
		if index > 0 {
			stageID = fmt.Sprintf("%s-%d", generateStageID, index+1)
		}
		batchPrompt := promptOptions
		batchPrompt.Sections = batch
		batchPrompt.MinWords = 0
		batchPrompt.ImagePlan = writingImagePrompt(opts.ImagePlan, opts.HTMLImageTypes, batch)
		preparers[stageID] = func(ctx context.Context, directory, _ string, _ *agent.StageAnswer) (agent.StagePreparation, error) {
			prompt := batchPrompt
			if prepareWriting != nil {
				var err error
				prompt, err = prepareWriting(ctx, directory, prompt)
				if err != nil {
					return agent.StagePreparation{}, err
				}
			}
			return agent.StagePreparation{Prompt: BuildPrompt(prompt)}, nil
		}
		validators[stageID] = func(ctx context.Context, directory string) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := checkOriginalImageManifest(directory, opts.Sections); err != nil {
				return err
			}
			return validateWritingBatch(directory, batch, format, filterProgress)
		}
		stages = append(stages, agent.Stage{
			ID: stageID, Prompt: BuildPrompt(batchPrompt), Tools: writingTools,
			OutputFile: ManifestFile, MaxRetries: 1,
		})
	}
	phases := []struct {
		id  string
		run func(context.Context, string, ProgressSnapshot) error
	}{
		{"word-adjusting", opts.OnWordRepair},
		{"auditing", opts.OnAudit},
		{"table-cleaning", opts.OnTableCleanup},
		{"layout-checking", opts.OnLayout},
	}
	snapshotForPostprocess := func(ctx context.Context, workspace string) (ProgressSnapshot, error) {
		if opts.Ready != nil {
			select {
			case <-opts.Ready:
			case <-ctx.Done():
				return ProgressSnapshot{}, ctx.Err()
			}
		}
		stopProgress()
		snapshot := snapshotProgress(filepath.Base(workspace), workspace, opts.Sections, format, filterProgress)
		if snapshot.DoneCount != snapshot.TotalCount {
			return ProgressSnapshot{}, fmt.Errorf("正文尚未完成：%d/%d 节", snapshot.DoneCount, snapshot.TotalCount)
		}
		return snapshot, nil
	}
	first := true
	for _, phase := range phases {
		if phase.run == nil {
			continue
		}
		initial := first
		first = false
		stages = append(stages, agent.Stage{ID: phase.id, SkipPrompt: true})
		validators[phase.id] = func(ctx context.Context, workspace string) error {
			snapshot, err := snapshotForPostprocess(ctx, workspace)
			if err != nil {
				return err
			}
			if opts.OnProgress != nil && initial {
				opts.OnProgress(snapshot)
			}
			return phase.run(ctx, workspace, snapshot)
		}
	}
	if opts.Resume != nil && opts.Resume.FinalizeOnly && len(pending) == 0 {
		const saveStage = "save-content"
		stages = []agent.Stage{{ID: saveStage, SkipPrompt: true}}
		validators[saveStage] = func(ctx context.Context, directory string) error {
			_, err := snapshotForPostprocess(ctx, directory)
			return err
		}
	}
	handle, err := r.agentSvc.StartTask(ctx, agent.TaskSpec{
		TenantID:              opts.TenantID,
		ProjectID:             opts.ProjectID,
		OwnerID:               opts.OwnerID,
		Type:                  "content-generation",
		Provider:              opts.Provider,
		Model:                 opts.Model,
		WorkspaceInstructions: BuildWorkspaceInstructions(opts.ToolDecls, opts.MinWords),
		ActiveTools:           []string{"read", "write", "edit", "bash", "grep", "ls", "find"},
		CustomTools:           opts.ToolDecls,
		DocumentHTMLFigures:   format == BodyFormatHTML,
		CheckHTMLFigureLayout: opts.CheckHTMLFigureLayout,
		Stages:                stages,
		StageValidators:       validators,
		StagePreparers:        preparers,
		Timeout:               2 * time.Hour,
		PrepareFiles:          map[string]string{"tender.md": opts.TenderMarkdownPath},
		PrepareContent:        prepareContent,
		ResumeFrom:            resumeSpec(opts.Resume),
		Finalize:              finalize,
		FinishAfterCommit:     true,
		OnPause:               onPause,
	}, opts.OnEvent)
	if err != nil {
		return nil, err
	}

	if opts.OnProgress != nil && handle.WorkspaceDir != "" {
		go r.pollWorkspaceProgress(handle, opts.Sections, format, filterProgress, func(snapshot ProgressSnapshot) {
			waitReady()
			progressMu.Lock()
			defer progressMu.Unlock()
			if !finished && planned.Load() && !restoring.Load() {
				opts.OnProgress(snapshot)
			}
		})
	}

	return &Result{
		TaskID:       handle.TaskID,
		SectionCount: len(opts.Sections),
		WorkspaceDir: handle.WorkspaceDir,
		Pause:        handle.Pause,
	}, nil
}

// Result 是生成结果。
type Result struct {
	TaskID       string                      `json:"taskId"`
	SectionCount int                         `json:"sectionCount"`
	WorkspaceDir string                      `json:"workspaceDir,omitempty"`
	Pause        func(context.Context) error `json:"-"`
}

// pollWorkspaceProgress 定时扫描工作区，把已完成小节推给业务层。
func (r *Runner) pollWorkspaceProgress(
	handle *agent.TaskHandle,
	sections []Section,
	format BodyFormat,
	filterProgress func([]SectionProgress) int,
	onProgress func(ProgressSnapshot),
) {
	if onProgress == nil {
		return
	}
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()

	lastDone := -1
	for {
		select {
		case <-handle.Done:
			return
		case <-ticker.C:
		}
		snapshot := snapshotProgress(handle.TaskID, handle.WorkspaceDir, sections, format, filterProgress)
		if snapshot.DoneCount == lastDone {
			continue
		}
		lastDone = snapshot.DoneCount
		onProgress(snapshot)
		if snapshot.DoneCount == snapshot.TotalCount {
			return
		}
	}
}

func snapshotProgress(taskID, workspaceDir string, sections []Section, format BodyFormat, filterProgress func([]SectionProgress) int) ProgressSnapshot {
	items, done := scanWorkspaceProgress(workspaceDir, sections, format)
	if filterProgress != nil {
		done = filterProgress(items)
	}
	progress := 10
	if len(sections) > 0 {
		progress += done * 80 / len(sections)
	}
	completed := make(map[string]string, done)
	for _, item := range items {
		if item.Status == "success" {
			completed[item.NodeID] = item.Content
		}
	}
	return ProgressSnapshot{
		TaskID: taskID, DoneCount: done, TotalCount: len(sections), Progress: progress,
		Sections: ProgressMap(items), Completed: completed,
	}
}

// CollectResult 收集生成结果。
//
// 读取清单和各节正文，返回结构化结果供业务层落库。
func CollectResult(workspaceDir string) (*CollectedResult, error) {
	root, err := os.OpenRoot(workspaceDir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	data, err := root.ReadFile(ManifestFile)
	if err != nil {
		return nil, fmt.Errorf("读取清单失败: %w", err)
	}

	var manifest Manifest
	if err := json.Unmarshal(cleanJSON(data), &manifest); err != nil {
		return nil, fmt.Errorf("解析清单失败: %w", err)
	}

	out := &CollectedResult{
		Sections:   make([]SectionContent, 0, len(manifest.Generated)),
		TotalWords: 0,
	}

	format := manifest.sectionBodyFormat(BodyFormatMarkdown)
	for _, st := range manifest.Generated {
		// 尝试多种文件名（Agent 可能改写文件名）
		body, err := readSectionFile(root, st, format)
		if err != nil {
			out.Sections = append(out.Sections, SectionContent{
				NodeID: st.NodeID,
				Title:  st.Title,
				Error:  err.Error(),
			})
			continue
		}

		out.TotalWords += body.Words

		out.Sections = append(out.Sections, SectionContent{
			NodeID:  st.NodeID,
			Title:   st.Title,
			File:    st.File,
			Content: body.Content,
			Words:   body.Words,
		})
	}

	return out, nil
}

// CollectedResult 是收集到的全部正文。
type CollectedResult struct {
	Sections   []SectionContent `json:"sections"`
	TotalWords int              `json:"totalWords"`
}

// SectionContent 是单节内容。
type SectionContent struct {
	NodeID  string `json:"nodeId"`
	Title   string `json:"title"`
	File    string `json:"file"`
	Content string `json:"content"`
	Words   int    `json:"words"`
	Error   string `json:"error,omitempty"`
}

// readSectionFile 读单节正文。
func readSectionFile(root *os.Root, st SectionState, format BodyFormat) (NormalizedSectionBody, error) {
	body, _, err := readSectionFileLocation(root, st, format)
	return body, err
}

func contentFilesForSave(workspaceDir string, sections []Section, format BodyFormat, hasOriginalImages bool, restoration *validatedOriginalRestoration) ([]string, error) {
	root, err := os.OpenRoot(workspaceDir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	manifest, err := readOriginalImageManifest(root, sections)
	if err != nil {
		return nil, err
	}
	format = manifest.sectionBodyFormat(format)
	files := make([]string, 0, len(sections))
	used := make(map[string]string, len(sections))
	for _, item := range manifest.Generated {
		status := normalizeSectionStatus(item.Status)
		body, location, err := readSectionFileLocation(root, item, format)
		if err != nil || strings.TrimSpace(body.Content) == "" || (status != "success" && status != "pending") {
			return nil, fmt.Errorf("小节「%s」没有通过保存前的正文校验", item.Title)
		}
		file := filepath.ToSlash(filepath.Clean(location))
		if !strings.HasPrefix(file, SectionsDir+"/") && (format != BodyFormatMarkdown || strings.Contains(file, "/") || !strings.EqualFold(filepath.Ext(file), ".md")) {
			return nil, fmt.Errorf("小节「%s」的正文文件不在章节目录中", item.Title)
		}
		if other, exists := used[file]; exists {
			return nil, fmt.Errorf("小节「%s」与「%s」使用了同一个正文文件", item.Title, other)
		}
		if hasOriginalImages {
			if err := verifyOriginalImagesInSection(item.NodeID, body.Content, restoration); err != nil {
				return nil, err
			}
		}
		used[file] = item.Title
		files = append(files, file)
	}
	return files, nil
}

func readSectionFileLocation(root *os.Root, st SectionState, format BodyFormat) (NormalizedSectionBody, string, error) {
	candidates := []string{st.Path, filepath.Join(SectionsDir, st.File), st.File,
		filepath.Join(SectionsDir, st.NodeID+format.extension())}
	for _, path := range candidates {
		if data, err := root.ReadFile(path); err == nil {
			body, err := NormalizeSectionBody(format, string(data))
			return body, path, err
		}
	}
	return NormalizedSectionBody{}, "", fmt.Errorf("正文文件不存在")
}

// sectionFileName 生成小节文件名。
//
// 用 NodeID 保证唯一，用标题前缀便于人阅读。
func sectionFileName(s Section) string {
	return expectedSectionFile(s, BodyFormatMarkdown, nil)
}

func expectedSectionFile(s Section, format BodyFormat, savedFiles map[string]string) string {
	if file := savedFiles[s.NodeID]; file != "" {
		return file
	}
	// 标题里的非安全字符转下划线
	safe := make([]rune, 0, 40)
	for _, r := range s.Title {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			safe = append(safe, r)
		case r >= 0x4e00 && r <= 0x9fff: // 中文保留
			safe = append(safe, r)
		default:
			if len(safe) > 0 && safe[len(safe)-1] != '_' {
				safe = append(safe, '_')
			}
		}
	}
	base := strings.Trim(string(safe), "_")
	if len([]rune(base)) > 30 {
		base = string([]rune(base)[:30])
	}
	if base == "" {
		base = "section"
	}
	return fmt.Sprintf("%s_%s%s", s.NodeID, base, format.extension())
}

// cleanJSON 清理可能被代码块包裹的 JSON。
func cleanJSON(data []byte) []byte {
	return []byte(textutil.StripCodeFence(string(data)))
}

// toolNames 从工具声明里提取名字。
func toolNames(decls []any) []string {
	out := make([]string, 0, len(decls))
	for _, d := range decls {
		b, err := json.Marshal(d)
		if err != nil {
			continue
		}
		var m struct {
			Name string `json:"name"`
		}
		if json.Unmarshal(b, &m) == nil && m.Name != "" {
			out = append(out, m.Name)
		}
	}
	return out
}

// resumeSpec 把业务层的 ResumeState 转成 agent 层参数。
func resumeSpec(state *ResumeState) *agent.ResumeSpec {
	if state == nil || state.TaskID == "" {
		return nil
	}
	return &agent.ResumeSpec{
		TaskID:       state.TaskID,
		WorkspaceDir: state.WorkspaceDir,
	}
}

// completedSectionList 把已完成集合转成有序列表（给 Prompt 用）。
//
// 排序是为了 Prompt 稳定 —— 同样的输入应该生成同样的 Prompt，
// 否则前缀缓存失效，每次都要重新计费。
func completedSectionList(state *ResumeState) []string {
	if state == nil || len(state.Completed) == 0 {
		return nil
	}
	ids := make([]string, 0, len(state.Completed))
	for id := range state.Completed {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// SetOnContentDone 注入正文产物入库后的回调。
func (r *Runner) SetOnContentDone(fn func(ctx context.Context, tenantID, projectID, taskID string, agentFailure, saveFailure error, restoration *OriginalRestorationStats) (publish func(), err error)) {
	r.onContentDone = fn
}
