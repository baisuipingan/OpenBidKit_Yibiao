package service

import (
	"encoding/json"
	"strings"

	"github.com/patrick/yibiao-web/internal/service/businesstemplate"
)

type businessFieldUnitKey struct {
	name, kind, subject, instruction, fillBy string
	tableID, options, link                   string
	row                                      int
	signature                                bool
}

// businessFillUnits uses stored Word coordinates so legacy automatic chapter
// fields marked manual by the old extractor can participate without re-extracting.
func businessFillUnits(snapshot *businessTemplateSnapshot) []businessFillUnit {
	chapterIDs := make(map[string]bool)
	for _, chapter := range snapshot.Fields.Chapters {
		if chapter.AutoFill && chapter.Generated == nil {
			chapterIDs[chapter.ID] = true
		}
	}
	autoIDs, _ := businesstemplate.ChapterFieldIDs(snapshot.Fields.Chapters, snapshot.Layout, chapterIDs)
	listRows := businesstemplate.ListRows(snapshot.Fields.Fields)
	positions := make(map[businessFieldUnitKey]int)
	units := make([]businessFillUnit, 0, len(snapshot.Fields.Fields))
	imageFollowers := make(map[string][]string)
	for _, field := range snapshot.Fields.Fields {
		if link := snapshot.Links[field.ID]; field.Kind == "attachment" && link.Kind == "attachment" {
			imageFollowers[link.Source] = append(imageFollowers[link.Source], field.ID)
		}
	}
	for _, field := range snapshot.Fields.Fields {
		if field.FillBy == "rule" || (field.Kind != "text" && field.Kind != "choice" && field.Kind != "select" && field.Kind != "attachment") {
			continue
		}
		link := snapshot.Links[field.ID]
		if link.Kind == "attachment" {
			continue
		}
		if !field.Signature && (field.FillBy == "ai" || autoIDs[field.ID]) {
			field.FillBy = "ai"
		} else {
			field.FillBy = "manual"
		}
		key := businessFieldUnitKey{
			name: field.Name, kind: field.Kind, subject: field.Subject, instruction: field.Instruction,
			fillBy: field.FillBy, signature: field.Signature, options: strings.Join(field.Options, "\x00"),
		}
		if link.Source != "" {
			key.link = link.Source + "\x00" + link.Form
		}
		if listRows[field.ID] {
			key.tableID, key.row = field.TableID, field.Row
		} else {
			field.TableID, field.Row, field.Entry = "", 0, false
		}
		ids := append([]string{field.ID}, imageFollowers[field.ID]...)
		if index, ok := positions[key]; ok {
			units[index].IDs = append(units[index].IDs, ids...)
		} else {
			positions[key] = len(units)
			units = append(units, businessFillUnit{Field: field, IDs: ids})
		}
	}
	return units
}

func confirmedBusinessValue(snapshot *businessTemplateSnapshot, ids []string) BusinessReviewValue {
	for _, id := range ids {
		value := BusinessReviewValue{Key: id, Value: snapshot.Values[id], Selected: snapshot.Selections[id], ImageID: snapshot.Attachments[id]}
		if businessReviewValueFilled(value) {
			return value
		}
	}
	return BusinessReviewValue{Key: ids[0]}
}

func businessReviewValueFilled(value BusinessReviewValue) bool {
	return strings.TrimSpace(value.Value) != "" || len(value.Selected) != 0 || value.ImageID != ""
}

func decodeBusinessAutoFillDraft(extra []byte, state *PlanState) *businessAutoFillDraft {
	review := state.BusinessContentReview
	if review == nil || (review.Status != "reviewing" && review.Status != "paused") {
		return nil
	}
	var saved struct {
		Draft *businessAutoFillDraft `json:"businessAutoFill"`
	}
	if json.Unmarshal(extra, &saved) != nil || saved.Draft == nil ||
		saved.Draft.TaskID != review.TaskID || saved.Draft.BaseID != review.BaseID {
		return nil
	}
	return saved.Draft
}

func businessReviewUnitValue(snapshot *businessTemplateSnapshot, draft *businessAutoFillDraft, unit businessFillUnit, available map[string]bool) BusinessReviewValue {
	value := confirmedBusinessValue(snapshot, unit.IDs)
	value.Key = unit.Field.ID
	if value.ImageID != "" && !available[value.ImageID] {
		value.ImageID = ""
	}
	if businessReviewValueFilled(value) {
		return value
	}
	if draft != nil {
		if suggestion, exists := draft.Values[unit.Field.ID]; exists && (suggestion.ImageID == "" || available[suggestion.ImageID]) {
			return suggestion
		}
		if draft.Unresolved[unit.Field.ID] != "" {
			return value
		}
	}
	for _, id := range unit.IDs {
		if suggestion := snapshot.Suggestions[id]; available[suggestion] {
			value.ImageID = suggestion
			break
		}
	}
	return value
}
