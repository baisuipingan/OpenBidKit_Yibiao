package outline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/patrick/yibiao-web/internal/service/agent"
	"github.com/patrick/yibiao-web/internal/service/storage"
)

const (
	keepOutline      = "接受当前结果"
	adjustOutline    = "允许 Agent 自行调整"
	customOutline    = "自定义需求"
	wordBaselineFile = "outline-word-baseline.json"
)

type WordAdjustmentStatus struct {
	Phase    string `json:"phase"`
	Current  int    `json:"current_leaf_count"`
	Target   int    `json:"target_leaf_count"`
	Attempts int    `json:"word_adjustment_attempts"`
	Warning  string `json:"word_adjustment_warning,omitempty"`
	Kind     string `json:"word_adjustment_warning_kind,omitempty"`
}

type WordAdjustmentCheckpoint struct {
	QuestionID   string               `json:"questionId"`
	DeadlineMS   int64                `json:"deadlineMs"`
	BaselineHash string               `json:"baselineHash"`
	Status       WordAdjustmentStatus `json:"status"`
	Answer       *agent.StageAnswer   `json:"answer,omitempty"`
	Result       string               `json:"result,omitempty"`
	FinalHash    string               `json:"finalHash,omitempty"`
}

func (opts StartOptions) hasWordAdjustment() bool {
	return opts.ReviewSelection != nil && opts.Mode != "standalone-business" &&
		opts.MaxLevels > 1 && targetAILeafCount(opts) > 0
}

type outlineWordAdjustment struct {
	mu            sync.Mutex
	opts          StartOptions
	confirmed     func() []*SelectionItem
	status        WordAdjustmentStatus
	checkpoint    *WordAdjustmentCheckpoint
	sessionID     string
	initial       []rawNode
	originalBytes []byte
	keep          bool
	timedOut      bool
	invalidResult bool
	recovering    bool
}

func newOutlineWordAdjustment(opts StartOptions, confirmed func() []*SelectionItem) *outlineWordAdjustment {
	if !opts.hasWordAdjustment() {
		return nil
	}
	return &outlineWordAdjustment{
		opts: opts, confirmed: confirmed, status: WordAdjustmentStatus{Target: targetAILeafCount(opts)}, checkpoint: opts.ResumeWordAdjustment, recovering: opts.ResumeWordAdjustment != nil,
	}
}

func (a *outlineWordAdjustment) prepare(ctx context.Context, workspace, sessionID string, answer *agent.StageAnswer) (agent.StagePreparation, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.sessionID = sessionID
	if !hasConfirmedAILeaves(a.confirmed()) {
		return agent.StagePreparation{Skip: true}, nil
	}
	if a.checkpoint == nil {
		nodes, err := readStageOutline(workspace, expandedFile, a.opts.MaxLevels)
		if err != nil {
			return agent.StagePreparation{}, err
		}
		if err := validateConfirmedNodes(a.confirmed(), nodes); err != nil {
			return agent.StagePreparation{}, err
		}
		a.status.Current = countAILeaves(nodes)
		if a.status.Current == a.status.Target {
			return agent.StagePreparation{Skip: true}, nil
		}
		data, err := readWorkspaceFile(workspace, expandedFile)
		if err != nil {
			return agent.StagePreparation{}, err
		}
		if err := os.WriteFile(filepath.Join(workspace, wordBaselineFile), data, 0o600); err != nil {
			return agent.StagePreparation{}, err
		}
		a.status.Phase = "word-adjusting"
		a.checkpoint = &WordAdjustmentCheckpoint{
			QuestionID: uuid.NewString(), DeadlineMS: time.Now().Add(10 * time.Minute).UnixMilli(),
			BaselineHash: storage.HashBytes(data), Status: a.status,
		}
		if err := a.save(ctx, workspace); err != nil {
			a.checkpoint = nil
			return agent.StagePreparation{}, err
		}
		a.initial, a.originalBytes = nodes, data
	}
	if a.originalBytes == nil {
		if err := a.restoreBaseline(workspace); err != nil {
			return agent.StagePreparation{}, err
		}
	}
	expired := time.Now().UnixMilli() >= a.checkpoint.DeadlineMS
	if a.checkpoint.Answer == nil && (answer != nil || expired) {
		persisted := agent.StageAnswer{Text: keepOutline, TimedOut: true}
		if !expired && answer != nil && !answer.TimedOut {
			persisted = agent.StageAnswer{Text: answer.Text}
		}
		a.checkpoint.Answer = &persisted
		if err := a.save(ctx, workspace); err != nil {
			a.checkpoint.Answer = nil
			return agent.StagePreparation{}, err
		}
	}
	if answer != nil && answer.PersistOnly {
		if a.checkpoint.Answer.TimedOut {
			return agent.StagePreparation{}, errors.New("目录字数问题已超时，已保留当前目录")
		}
		if a.checkpoint.Answer.Text != answer.Text {
			return agent.StagePreparation{}, errors.New("目录字数问题已经回答")
		}
		return agent.StagePreparation{Skip: true}, nil
	}
	if a.checkpoint.Answer == nil {
		if err := a.publish(ctx, workspace); err != nil {
			return agent.StagePreparation{}, err
		}
		difference := max(a.status.Current-a.status.Target, a.status.Target-a.status.Current)
		return agent.StagePreparation{Question: &agent.StageQuestion{
			Question:   fmt.Sprintf("当前目录有 %d 个 AI 生成小节，目标约为 %d 个，相差 %d 个。可以保留现有结构，也可以在招标要求允许的范围内调整。", a.status.Current, a.status.Target, difference),
			QuestionID: a.checkpoint.QuestionID, DeadlineMS: a.checkpoint.DeadlineMS,
			Options: []string{keepOutline, adjustOutline}, DefaultAnswer: keepOutline, CustomOption: customOutline,
		}}, nil
	}
	answer = a.checkpoint.Answer
	a.keep = answer.TimedOut || strings.TrimSpace(answer.Text) == "" || answer.Text == keepOutline
	a.timedOut = answer.TimedOut
	if a.keep {
		return agent.StagePreparation{Skip: true}, nil
	}
	if a.checkpoint.Result != "" {
		return agent.StagePreparation{Skip: true}, a.applyResult(workspace)
	}
	if a.status.Attempts == 0 {
		a.status.Attempts = 1
		if err := a.save(ctx, workspace); err != nil {
			a.status.Attempts = 0
			return agent.StagePreparation{}, err
		}
	}
	if _, err := os.Stat(filepath.Join(workspace, wordAdjustedFile)); err == nil {
		return agent.StagePreparation{Skip: true}, a.selectResult(ctx, workspace)
	}
	if err := os.WriteFile(filepath.Join(workspace, expandedFile), a.originalBytes, 0o600); err != nil {
		return agent.StagePreparation{}, err
	}
	prompt := fmt.Sprintf(
		"读取 outline-expanded.json、outline-confirmed.json、tender.md 和已有的 score-analysis.md。当前有 %d 个 AI 生成小节，目标约为 %d 个。"+
			"仅在已确认的 AI 技术分支下合理合并或拆分，遵守招标对分节、强制标题和评分映射的要求，保持已确认章节与商务格式。"+
			"保留适用的原方案标题和相对次序。招标限制或目录质量不允许达到目标时保留有效结构。"+
			"\n将调整后的完整目录写入 outline-word-adjusted.json，沿用 outline-expanded.json 的 JSON 结构。不得修改原有文件。",
		a.status.Current, a.status.Target,
	)
	if answer.Text != adjustOutline {
		prompt += "\n用户补充要求（仍须遵守上述限制）\n" + answer.Text
	}
	return agent.StagePreparation{Prompt: prompt}, a.publish(ctx, workspace)
}

func (a *outlineWordAdjustment) validate(ctx context.Context, workspace string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.selectResult(ctx, workspace)
}

func (a *outlineWordAdjustment) selectResult(ctx context.Context, workspace string) error {
	nodes, err := readStageOutline(workspace, wordAdjustedFile, a.opts.MaxLevels)
	if err == nil {
		err = validateConfirmedNodes(a.confirmed(), nodes)
	}
	if err == nil && !slices.Equal(protectedLeaves(a.initial), protectedLeaves(nodes)) {
		err = fmt.Errorf("调整结果改变了非 AI 章节")
	}
	if err != nil {
		a.checkpoint.Result = "baseline"
	} else {
		data, err := readWorkspaceFile(workspace, wordAdjustedFile)
		if err != nil {
			return err
		}
		a.checkpoint.Result = storage.HashBytes(data)
	}
	if err := a.save(ctx, workspace); err != nil {
		a.checkpoint.Result = ""
		return err
	}
	return a.applyResult(workspace)
}

func (a *outlineWordAdjustment) applyResult(workspace string) error {
	data := a.originalBytes
	if a.checkpoint.Result == "baseline" {
		a.invalidResult, a.keep = true, true
	} else {
		var err error
		data, err = readWorkspaceFile(workspace, wordAdjustedFile)
		if err != nil || storage.HashBytes(data) != a.checkpoint.Result {
			return errors.New("目录字数调整结果已缺失或改变")
		}
	}
	return os.WriteFile(filepath.Join(workspace, expandedFile), data, 0o600)
}

func (a *outlineWordAdjustment) restoreBaseline(workspace string) error {
	data, err := readWorkspaceFile(workspace, wordBaselineFile)
	if err != nil || storage.HashBytes(data) != a.checkpoint.BaselineHash {
		return errors.New("原任务的确认目录草稿已缺失或改变")
	}
	var draft struct{ Outline []rawNode }
	if err := json.Unmarshal(cleanJSON(data), &draft); err != nil {
		return err
	}
	if err := validateConfirmedNodes(a.confirmed(), draft.Outline); err != nil {
		return err
	}
	a.initial, a.originalBytes, a.status = draft.Outline, data, a.checkpoint.Status
	return nil
}

func (a *outlineWordAdjustment) save(ctx context.Context, workspace string) error {
	a.checkpoint.Status = a.status
	if a.opts.SaveWordCheckpoint == nil {
		return nil
	}
	return a.opts.SaveWordCheckpoint(ctx, filepath.Base(workspace), a.sessionID, a.checkpoint)
}

func (a *outlineWordAdjustment) prepareReview(ctx context.Context, workspace, _ string, _ *agent.StageAnswer) (agent.StagePreparation, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.keep || (a.checkpoint != nil && a.checkpoint.FinalHash != "") {
		return agent.StagePreparation{Skip: true}, a.finishReview(ctx, workspace)
	}
	if a.checkpoint != nil && a.recovering {
		if _, err := os.Stat(filepath.Join(workspace, OutlineFile)); err == nil {
			if err := a.finishReview(ctx, workspace); err == nil {
				return agent.StagePreparation{Skip: true}, nil
			}
		}
	}
	return agent.StagePreparation{}, nil
}

func (a *outlineWordAdjustment) review(ctx context.Context, workspace string) error {
	if a == nil || !hasConfirmedAILeaves(a.confirmed()) {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.finishReview(ctx, workspace)
}

func (a *outlineWordAdjustment) finishReview(ctx context.Context, workspace string) error {
	if a.keep {
		if err := os.WriteFile(filepath.Join(workspace, OutlineFile), a.originalBytes, 0o600); err != nil {
			return err
		}
	}
	if a.checkpoint != nil && a.checkpoint.FinalHash != "" {
		data, err := readWorkspaceFile(workspace, OutlineFile)
		if err != nil || storage.HashBytes(data) != a.checkpoint.FinalHash {
			return errors.New("最终目录已缺失或改变")
		}
	}
	nodes, err := readStageOutline(workspace, OutlineFile, a.opts.MaxLevels)
	if err == nil {
		err = validateConfirmedNodes(a.confirmed(), nodes)
	}
	if err == nil && a.initial != nil && !slices.Equal(protectedLeaves(a.initial), protectedLeaves(nodes)) {
		err = errors.New("复核结果改变了非 AI 章节")
	}
	if err != nil {
		return err
	}
	a.status.Phase = "done"
	a.status.Current = countAILeaves(nodes)
	a.status.Kind, a.status.Warning = "", ""
	if a.status.Current != a.status.Target {
		a.status.Kind = "leaf-count"
		reason := "实际目录小节数量与估算目标不同。"
		switch {
		case a.invalidResult:
			reason = "调整结果未通过结构校验，已保留原目录。"
		case a.timedOut:
			reason = "回答超时，已保留当前目录。"
		case a.keep:
			reason = "已按您的选择保留当前目录。"
		case a.status.Attempts > 0:
			reason = "已按允许范围调整，仍有差异。"
		}
		a.status.Warning = fmt.Sprintf("AI 生成小节目标约为 %d 个，实际 %d 个。%s", a.status.Target, a.status.Current, reason)
	}
	if a.checkpoint != nil && a.checkpoint.FinalHash == "" {
		data, err := readWorkspaceFile(workspace, OutlineFile)
		if err != nil {
			return err
		}
		a.checkpoint.FinalHash = storage.HashBytes(data)
		if err := a.save(ctx, workspace); err != nil {
			a.checkpoint.FinalHash = ""
			return err
		}
	}
	return a.publish(ctx, workspace)
}

func (a *outlineWordAdjustment) publish(ctx context.Context, workspace string) error {
	if a.opts.OnWordAdjustment == nil {
		return nil
	}
	return a.opts.OnWordAdjustment(ctx, filepath.Base(workspace), a.status)
}

func isAILeaf(node rawNode) bool {
	mode := normalizeContentMode(node.ContentMode)
	return len(node.Children) == 0 && (mode == "ai-generate" || mode == "technical")
}

func countAILeaves(nodes []rawNode) int {
	count := 0
	for _, node := range nodes {
		if len(node.Children) > 0 {
			count += countAILeaves(node.Children)
		} else if isAILeaf(node) {
			count++
		}
	}
	return count
}

func hasConfirmedAILeaves(nodes []*SelectionItem) bool {
	for _, node := range nodes {
		if len(node.Children) > 0 {
			if hasConfirmedAILeaves(node.Children) {
				return true
			}
		} else if node.ContentMode == "ai-generate" {
			return true
		}
	}
	return false
}

func protectedLeaves(nodes []rawNode) []string {
	var protected []string
	var walk func([]rawNode, string)
	walk = func(nodes []rawNode, parent string) {
		for _, node := range nodes {
			path := parent + "\x00" + node.Title
			if len(node.Children) > 0 {
				walk(node.Children, path)
			} else if !isAILeaf(node) {
				protected = append(protected, path+"\x00"+node.ContentMode+"\x00"+node.RuleBasis)
			}
		}
	}
	walk(nodes, "")
	return protected
}
