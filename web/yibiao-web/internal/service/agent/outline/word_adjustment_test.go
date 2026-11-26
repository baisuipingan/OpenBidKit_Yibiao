package outline

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/patrick/yibiao-web/internal/service/agent"
)

const mismatchOutline = "{\"outline\":[{\"title\":\"技术方案\",\"content_mode\":\"ai-generate\"},{\"title\":\"承诺书\",\"content_mode\":\"template-fill\"}]}"
const alignedOutline = "{\"outline\":[{\"title\":\"技术方案\",\"children\":[{\"title\":\"甲\",\"content_mode\":\"ai-generate\"},{\"title\":\"乙\",\"content_mode\":\"ai-generate\"}]},{\"title\":\"承诺书\",\"content_mode\":\"template-fill\"}]}"

func TestOutlineWordAdjustment(t *testing.T) {
	for _, tc := range []struct {
		name         string
		expanded     string
		answer       *agent.StageAnswer
		candidate    string
		wantQuestion bool
		wantAttempts int
		wantCurrent  int
		wantWarning  string
	}{
		{name: "matching count", expanded: alignedOutline, wantCurrent: 2},
		{name: "keep", expanded: mismatchOutline, answer: &agent.StageAnswer{Text: keepOutline}, wantQuestion: true,
			wantCurrent: 1, wantWarning: "已按您的选择保留"},
		{name: "timeout", expanded: mismatchOutline, answer: &agent.StageAnswer{Text: adjustOutline, TimedOut: true}, wantQuestion: true,
			wantCurrent: 1, wantWarning: "回答超时"},
		{name: "automatic", expanded: mismatchOutline, answer: &agent.StageAnswer{Text: adjustOutline}, candidate: alignedOutline,
			wantQuestion: true, wantAttempts: 1, wantCurrent: 2},
		{name: "custom", expanded: mismatchOutline, answer: &agent.StageAnswer{Text: "保留巡检方式"}, candidate: alignedOutline,
			wantQuestion: true, wantAttempts: 1, wantCurrent: 2},
		{name: "protected root", expanded: mismatchOutline, answer: &agent.StageAnswer{Text: adjustOutline},
			candidate: strings.Replace(alignedOutline, "承诺书", "变更后", 1), wantQuestion: true, wantAttempts: 1,
			wantCurrent: 1, wantWarning: "未通过结构校验"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			workspace := t.TempDir()
			write := func(name, data string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(workspace, name), []byte(data), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			read := func(name string) string {
				t.Helper()
				data, err := readWorkspaceFile(workspace, name)
				if err != nil {
					t.Fatal(err)
				}
				return string(data)
			}
			write(expandedFile, tc.expanded)
			statuses := []WordAdjustmentStatus{}
			task := newOutlineWordAdjustment(StartOptions{
				MaxLevels: 6, MinimumWords: 200, MaximumWords: 200, SectionWords: 100,
				ReviewSelection: func(context.Context, string, Selection) (Selection, error) { return Selection{}, nil },
				OnWordAdjustment: func(_ context.Context, _ string, status WordAdjustmentStatus) error {
					statuses = append(statuses, status)
					return nil
				},
			}, func() []*SelectionItem {
				return []*SelectionItem{{Title: "技术方案", ContentMode: "ai-generate"}, {Title: "承诺书", ContentMode: "template-fill"}}
			})
			prep, err := task.prepare(t.Context(), workspace, "session", nil)
			if err != nil || (prep.Question != nil) != tc.wantQuestion || prep.Skip == tc.wantQuestion {
				t.Fatalf("initial preparation = %+v, %v", prep, err)
			}
			if tc.wantQuestion {
				if prep.Question.CustomOption != customOutline || prep.Question.DefaultAnswer != keepOutline ||
					!strings.Contains(prep.Question.Question, "相差 1 个") {
					t.Fatalf("question = %+v", prep.Question)
				}
				prep, err = task.prepare(t.Context(), workspace, "session", tc.answer)
				if err != nil || prep.Skip != (tc.candidate == "") {
					t.Fatalf("answered preparation = %+v, %v", prep, err)
				}
				if tc.name == "custom" && !strings.Contains(prep.Prompt, tc.answer.Text) {
					t.Fatalf("prompt omitted custom answer: %s", prep.Prompt)
				}
			}
			if tc.candidate != "" {
				write(wordAdjustedFile, tc.candidate)
				if err := task.validate(t.Context(), workspace); err != nil {
					t.Fatal(err)
				}
			}
			write(OutlineFile, read(expandedFile))
			if err := task.review(t.Context(), workspace); err != nil {
				t.Fatal(err)
			}
			final := statuses[len(statuses)-1]
			if final.Phase != "done" || final.Target != 2 || final.Current != tc.wantCurrent ||
				final.Attempts != tc.wantAttempts || !strings.Contains(final.Warning, tc.wantWarning) {
				t.Fatalf("final status = %+v", final)
			}
			if task.keep && read(OutlineFile) != tc.expanded {
				t.Fatal("keep or failed adjustment changed the accepted expanded outline")
			}
		})
	}
}

func TestOutlineWordAdjustmentDeadline(t *testing.T) {
	for _, name := range []string{"late answer", "expired after restart", "accepted before timeout"} {
		t.Run(name, func(t *testing.T) {
			workspace := t.TempDir()
			if err := os.WriteFile(filepath.Join(workspace, expandedFile), []byte(mismatchOutline), 0o600); err != nil {
				t.Fatal(err)
			}
			var saved WordAdjustmentCheckpoint
			opts := StartOptions{
				MaxLevels: 6, MinimumWords: 200, MaximumWords: 200, SectionWords: 100,
				ReviewSelection: func(context.Context, string, Selection) (Selection, error) { return Selection{}, nil },
				SaveWordCheckpoint: func(_ context.Context, _, _ string, checkpoint *WordAdjustmentCheckpoint) error {
					saved = *checkpoint
					return nil
				},
			}
			confirmed := func() []*SelectionItem {
				return []*SelectionItem{{Title: "技术方案", ContentMode: "ai-generate"}, {Title: "承诺书", ContentMode: "template-fill"}}
			}
			adjustment := newOutlineWordAdjustment(opts, confirmed)
			question, err := adjustment.prepare(t.Context(), workspace, "session", nil)
			if err != nil || question.Question == nil {
				t.Fatalf("initial question = %+v, %v", question, err)
			}
			submission := &agent.StageAnswer{Text: "保留巡检方式", PersistOnly: true}
			if name == "accepted before timeout" {
				if _, err := adjustment.prepare(t.Context(), workspace, "session", submission); err != nil {
					t.Fatal(err)
				}
			}
			saved.DeadlineMS = time.Now().Add(-time.Second).UnixMilli()
			opts.ResumeWordAdjustment = &saved
			adjustment = newOutlineWordAdjustment(opts, confirmed)
			if name == "late answer" {
				_, err := adjustment.prepare(t.Context(), workspace, "resumed", submission)
				if err == nil || !strings.Contains(err.Error(), "已超时") || saved.Answer == nil || !saved.Answer.TimedOut {
					t.Fatalf("late answer = %v, saved answer = %+v", err, saved.Answer)
				}
			}
			var timeoutCallback *agent.StageAnswer
			if name != "expired after restart" {
				timeoutCallback = &agent.StageAnswer{Text: keepOutline, TimedOut: true}
			}
			prep, err := adjustment.prepare(t.Context(), workspace, "resumed", timeoutCallback)
			if err != nil || prep.Question != nil || saved.Answer == nil {
				t.Fatalf("resumed preparation = %+v, answer = %+v, error = %v", prep, saved.Answer, err)
			}
			if name == "accepted before timeout" {
				if prep.Skip || !strings.Contains(prep.Prompt, submission.Text) || saved.Answer.TimedOut || saved.Answer.Text != submission.Text {
					t.Fatalf("accepted answer was replaced: %+v, %+v", prep, saved.Answer)
				}
			} else if !prep.Skip || !saved.Answer.TimedOut || saved.Answer.Text != keepOutline {
				t.Fatalf("expired question was not skipped: %+v, %+v", prep, saved.Answer)
			}
		})
	}
}

func TestOutlineWordAdjustmentResumeValidatesBaselineAndAdoptsModelWrite(t *testing.T) {
	workspace := t.TempDir()
	write := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(workspace, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	opts := StartOptions{
		MaxLevels: 6, MinimumWords: 200, MaximumWords: 200, SectionWords: 100,
		ReviewSelection: func(context.Context, string, Selection) (Selection, error) { return Selection{}, nil },
	}
	confirmed := func() []*SelectionItem {
		return []*SelectionItem{{Title: "技术方案", ContentMode: "ai-generate"}, {Title: "承诺书", ContentMode: "template-fill"}}
	}
	write(expandedFile, mismatchOutline)
	stopped := newOutlineWordAdjustment(opts, confirmed)
	pending, err := stopped.prepare(t.Context(), workspace, "first", nil)
	if err != nil || pending.Question == nil {
		t.Fatalf("checkpoint question = %+v, %v", pending, err)
	}
	_, err = stopped.prepare(t.Context(), workspace, "first", &agent.StageAnswer{Text: "补充复核", PersistOnly: true})
	if err != nil || stopped.checkpoint.Answer == nil {
		t.Fatalf("commit answer failed: %v", err)
	}
	opts.ResumeWordAdjustment = stopped.checkpoint
	resumed := newOutlineWordAdjustment(opts, confirmed)
	write(wordAdjustedFile, alignedOutline)
	stage, err := resumed.prepare(t.Context(), workspace, "resumed", nil)
	if err != nil || !stage.Skip || resumed.checkpoint.Result == "" {
		t.Fatalf("adopting already written adjustment = %+v, %v", stage, err)
	}
	write(OutlineFile, alignedOutline)
	review, err := resumed.prepareReview(t.Context(), workspace, "resumed", nil)
	if err != nil || !review.Skip || resumed.checkpoint.FinalHash == "" {
		t.Fatalf("adopting already written final tree = %+v, %v", review, err)
	}
	write(wordBaselineFile, alignedOutline)
	rejected := newOutlineWordAdjustment(opts, confirmed)
	if _, err := rejected.prepare(t.Context(), workspace, "rejected", nil); err == nil {
		t.Fatal("restored checkpoint accepted a modified original outline")
	}
}
