package content

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"slices"
	"sort"

	"github.com/patrick/yibiao-web/internal/service/storage"
)

const (
	wordRepairCheckpointFile = ".word-repair.json"
	wordRepairMaxRounds      = 2
	wordRepairMinimumChange  = 100
	wordRepairFailureLimit   = 10
)

type WordRepairOptions struct {
	MinimumWords, MaximumWords int
	Sections                   []Section
	Completed                  map[string]string
	ProjectOverview            string
	GlobalFacts                string
	GlobalFactsMode            string
	Rewrite                    func(context.Context, WordRepairRequest) (string, error)
	OnProgress                 func(WordRepairProgress) error
}

type WordRepairRequest struct {
	System    string
	Messages  []WordRepairMessage
	SectionID string
}

type WordRepairMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type WordRepairFailure struct {
	SectionID string `json:"sectionId"`
	Title     string `json:"title"`
	Reason    string `json:"reason"`
}

type WordRepairProgress struct {
	Status                     string
	Round                      int
	MinimumWords, MaximumWords int
	InitialWords, CurrentWords int
	Planned, Completed         int
	Rewritten                  int
	Failures                   []WordRepairFailure
	InRange                    bool
}

type wordRepairJob struct {
	SectionID  string `json:"sectionId"`
	SourceHash string `json:"sourceHash"`
	FromWords  int    `json:"fromWords"`
	Target     int    `json:"target"`
}

type wordRepairResult struct {
	Pending   string `json:"pending,omitempty"`
	Applied   bool   `json:"applied,omitempty"`
	Error     string `json:"error,omitempty"`
	Retryable bool   `json:"retryable,omitempty"`
}

type wordRepairCheckpoint struct {
	Minimum    int                         `json:"minimum"`
	Maximum    int                         `json:"maximum"`
	SectionIDs []string                    `json:"sectionIds"`
	Targets    map[string]int              `json:"targets"`
	Round      int                         `json:"round"`
	Direction  string                      `json:"direction,omitempty"`
	Initial    int                         `json:"initial"`
	RoundStart int                         `json:"roundStart"`
	Current    int                         `json:"current"`
	Planned    int                         `json:"planned"`
	Processed  int                         `json:"processed"`
	Jobs       []wordRepairJob             `json:"jobs"`
	Results    map[string]wordRepairResult `json:"results"`
	Failures   map[string]string           `json:"failures"`
	Rewritten  map[string]bool             `json:"rewritten"`
	Completed  bool                        `json:"completed"`
}

type wordRepairSection struct {
	Section
	body   string
	markup wordRepairMarkup
}

// RunWordRepair adjusts this task's generated technical sections and checkpoints
// accepted model output before replacing its source file.
func RunWordRepair(ctx context.Context, directory string, opts WordRepairOptions) error {
	if opts.MinimumWords <= 0 && opts.MaximumWords <= 0 {
		return nil
	}
	if opts.MaximumWords > 0 && opts.MinimumWords > opts.MaximumWords {
		return errors.New("正文最少字数不能大于最多字数")
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	workspace, err := OpenLayoutWorkspace(directory, opts.Completed)
	if err != nil {
		return err
	}
	defer workspace.Close()
	sections := make(map[string]*wordRepairSection, len(opts.Sections))
	sectionIDs := make([]string, 0, len(opts.Sections))
	for _, section := range opts.Sections {
		if !workspace.CanRepair(section.NodeID) || sections[section.NodeID] != nil {
			return fmt.Errorf("字数校正缺少有效的小节文件：%s", section.Title)
		}
		body := opts.Completed[section.NodeID]
		markup, err := splitWordRepairMarkup(body)
		if err != nil {
			return fmt.Errorf("读取字数校正小节 %s：%w", section.Title, err)
		}
		sectionIDs = append(sectionIDs, section.NodeID)
		sections[section.NodeID] = &wordRepairSection{Section: section, body: body, markup: markup}
	}
	usedFiles := make(map[string]string, len(workspace.files))
	for id, location := range workspace.files {
		other := usedFiles[location]
		if other != "" && (sections[id] != nil || sections[other] != nil) {
			return errors.New("字数校正小节文件同时被其他小节引用")
		}
		usedFiles[location] = id
	}

	var checkpoint wordRepairCheckpoint
	raw, err := workspace.root.ReadFile(wordRepairCheckpointFile)
	switch {
	case err == nil:
		if err := json.Unmarshal(raw, &checkpoint); err != nil {
			return fmt.Errorf("读取字数校正进度失败：%w", err)
		}
		if checkpoint.Minimum != opts.MinimumWords || checkpoint.Maximum != opts.MaximumWords ||
			!slices.Equal(checkpoint.SectionIDs, sectionIDs) {
			return errors.New("字数校正的章节范围或目标已变更，请重新生成正文")
		}
		for id, section := range sections {
			section.TargetWords = checkpoint.Targets[id]
		}
	case os.IsNotExist(err):
		checkpoint = wordRepairCheckpoint{
			Minimum: opts.MinimumWords, Maximum: opts.MaximumWords, SectionIDs: sectionIDs,
			Targets: make(map[string]int, len(sections)), Failures: make(map[string]string), Rewritten: make(map[string]bool),
		}
		for id, section := range sections {
			checkpoint.Targets[id] = section.TargetWords
		}
		checkpoint.Initial = wordRepairTotal(sections)
		checkpoint.prepareRound(sections)
		if err := checkpoint.save(workspace); err != nil {
			return err
		}
	default:
		return err
	}

	publish := func() error {
		if opts.OnProgress == nil {
			return nil
		}
		progress := WordRepairProgress{
			Status: "running", Round: checkpoint.Round,
			MinimumWords: checkpoint.Minimum, MaximumWords: checkpoint.Maximum,
			InitialWords: checkpoint.Initial, CurrentWords: checkpoint.Current,
			Planned: checkpoint.Planned, Completed: checkpoint.Processed,
			Rewritten: len(checkpoint.Rewritten), InRange: checkpoint.direction(checkpoint.Current) == "",
		}
		if checkpoint.Completed {
			progress.Status = "completed"
		} else {
			for _, result := range checkpoint.Results {
				if result.Applied || result.Error != "" {
					progress.Completed++
				}
			}
		}
		for _, id := range sectionIDs {
			if reason := checkpoint.Failures[id]; reason != "" {
				progress.Failures = append(progress.Failures, WordRepairFailure{
					SectionID: id, Title: sections[id].Title, Reason: reason,
				})
			}
		}
		return opts.OnProgress(progress)
	}

	for !checkpoint.Completed {
		if err := publish(); err != nil {
			return err
		}
		consecutiveFailures := 0
		for _, job := range checkpoint.Jobs {
			if err := ctx.Err(); err != nil {
				return err
			}
			section := sections[job.SectionID]
			if section == nil {
				return errors.New("字数校正进度包含本次任务以外的小节")
			}
			result := checkpoint.Results[job.SectionID]
			if result.Applied || (result.Error != "" && !result.Retryable) {
				continue
			}
			if result.Pending == "" {
				if storage.HashBytes([]byte(section.body)) != job.SourceHash {
					return fmt.Errorf("小节 %s 已变更，请重新生成正文", section.Title)
				}
				if opts.Rewrite == nil {
					return errors.New("字数校正模型尚未配置")
				}
				result, err = rewriteWordRepairSection(ctx, opts, *section, job)
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if err != nil {
					consecutiveFailures++
					result = wordRepairResult{Error: err.Error(), Retryable: true}
				} else {
					consecutiveFailures = 0
				}
				checkpoint.Results[job.SectionID] = result
				if result.Error != "" {
					checkpoint.Failures[job.SectionID] = result.Error
				}
				if err := checkpoint.save(workspace); err != nil {
					return err
				}
			}
			if result.Pending != "" {
				if err := ctx.Err(); err != nil {
					return err
				}
				if err := workspace.ReplaceSection(job.SectionID, job.SourceHash, result.Pending); err != nil {
					return err
				}
				section.body = result.Pending
				section.markup, err = splitWordRepairMarkup(result.Pending)
				if err != nil {
					return err
				}
				delete(checkpoint.Failures, job.SectionID)
				checkpoint.Rewritten[job.SectionID] = true
				result.Pending, result.Applied = "", true
				checkpoint.Results[job.SectionID] = result
				checkpoint.Current = wordRepairTotal(sections)
				if err := checkpoint.save(workspace); err != nil {
					return err
				}
			}
			if err := publish(); err != nil {
				return err
			}
			if consecutiveFailures >= wordRepairFailureLimit {
				return fmt.Errorf("字数校正连续 %d 次模型请求失败，可在恢复服务后继续：%s", consecutiveFailures, result.Error)
			}
		}

		checkpoint.Current = wordRepairTotal(sections)
		checkpoint.Processed += len(checkpoint.Jobs)
		progressed := checkpoint.Direction == "expand" && checkpoint.Current > checkpoint.RoundStart ||
			checkpoint.Direction == "shrink" && checkpoint.Current < checkpoint.RoundStart
		if !progressed || checkpoint.Round >= wordRepairMaxRounds || checkpoint.direction(checkpoint.Current) == "" {
			checkpoint.Completed = true
		} else {
			checkpoint.prepareRound(sections)
		}
		if err := checkpoint.save(workspace); err != nil {
			return err
		}
	}
	return publish()
}

func (c *wordRepairCheckpoint) save(workspace *LayoutWorkspace) error {
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	return workspace.replace(wordRepairCheckpointFile, raw)
}

func wordRepairTotal(sections map[string]*wordRepairSection) int {
	total := 0
	for _, section := range sections {
		total += section.markup.words
	}
	return total
}

func (c *wordRepairCheckpoint) direction(total int) string {
	switch {
	case c.Minimum > 0 && total < c.Minimum:
		return "expand"
	case c.Maximum > 0 && total > c.Maximum:
		return "shrink"
	default:
		return ""
	}
}

func (c *wordRepairCheckpoint) prepareRound(sections map[string]*wordRepairSection) {
	c.Current = wordRepairTotal(sections)
	c.Direction = c.direction(c.Current)
	if c.Direction == "" {
		c.Completed = true
		return
	}
	bound, sign, limitPercent := c.Minimum, 1, 60
	if c.Direction == "shrink" {
		bound, sign, limitPercent = c.Maximum, -1, 40
	}
	margin := int(math.Round(float64(bound) * 0.02))
	if c.Minimum > 0 && c.Maximum > 0 {
		margin = min(margin, (c.Maximum-c.Minimum)/2)
	}
	remaining := (bound + sign*margin - c.Current) * sign

	type allocation struct {
		id                       string
		deviation, limit, amount int
	}
	ordered := make([]allocation, 0, len(c.SectionIDs))
	for _, id := range c.SectionIDs {
		section := sections[id]
		deviation := 0
		if section.TargetWords > 0 {
			deviation = (section.TargetWords - section.markup.words) * sign
		}
		ordered = append(ordered, allocation{
			id: id, deviation: deviation, limit: section.markup.editableWords * limitPercent / 100,
		})
	}
	candidates := make([]*allocation, 0, len(ordered))
	for i := range ordered {
		candidates = append(candidates, &ordered[i])
	}
	allocate := func(candidate *allocation, available int) {
		amount := min(available, max(remaining, wordRepairMinimumChange))
		if amount >= wordRepairMinimumChange {
			candidate.amount += amount
			remaining -= amount
		}
	}
	sort.SliceStable(candidates, func(i, j int) bool { return candidates[i].deviation > candidates[j].deviation })
	for _, candidate := range candidates {
		if remaining <= 0 || candidate.deviation <= 0 {
			break
		}
		allocate(candidate, min(candidate.deviation, candidate.limit))
	}
	// Match the desktop's outline-order tie breaker on the capacity pass.
	for i := range ordered {
		candidates[i] = &ordered[i]
	}
	sort.SliceStable(candidates, func(i, j int) bool { return candidates[i].limit > candidates[j].limit })
	for _, candidate := range candidates {
		if remaining <= 0 {
			break
		}
		allocate(candidate, candidate.limit-candidate.amount)
	}

	c.Jobs = nil
	for _, candidate := range ordered {
		if candidate.amount <= 0 {
			continue
		}
		section := sections[candidate.id]
		c.Jobs = append(c.Jobs, wordRepairJob{
			SectionID: candidate.id, SourceHash: storage.HashBytes([]byte(section.body)),
			FromWords: section.markup.words, Target: section.markup.words + sign*candidate.amount,
		})
	}
	if len(c.Jobs) == 0 {
		c.Completed = true
		return
	}
	c.Round++
	c.RoundStart = c.Current
	c.Planned += len(c.Jobs)
	c.Results = make(map[string]wordRepairResult, len(c.Jobs))
}
