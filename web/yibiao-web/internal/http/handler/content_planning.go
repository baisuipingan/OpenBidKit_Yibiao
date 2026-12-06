package handler

import (
	"context"
	"encoding/json"

	"github.com/patrick/yibiao-web/internal/service"
	"github.com/patrick/yibiao-web/internal/service/agent/content"
	"github.com/patrick/yibiao-web/internal/service/imageplan"
)

// EnableContentPlanning registers the native Web writing-plan stage.
func (h *Content) EnableContentPlanning() {
	h.contentPlanningEnabled = true
}

func contentPlanningOptions(state *service.PlanState, req generateRequest, sections []content.Section) (*content.PlanningOptions, error) {
	outline, _ := contentSections(state, generateRequest{Force: true})
	options := &content.PlanningOptions{
		Overview: state.ProjectOverview, Outline: outline, TotalWords: req.TotalWords, ReuseExisting: !req.Force,
		Existing: make(map[string]content.SectionPlanState), ImageOptions: &imageplan.Options{},
		HTMLImageTypes: contentHTMLImageTypes(state),
	}
	count := imageCountForSections(req, len(sections))
	if !req.Force && len(sections) < len(outline) {
		previous, err := service.SavedContentImagePlan(state.ContentGenerationTask)
		if err != nil {
			return nil, err
		}
		if previous != nil {
			completed := contentSectionSet(outline)
			for _, section := range sections {
				delete(completed, section.NodeID)
			}
			options.RetainedImages = previous.Plan.ForSections(completed)
			used := options.RetainedImages.TotalImages
			if req.UseSavedImageLayouts {
				used = options.RetainedImages.TotalGroups
			}
			count = imageCountForSections(req, len(outline)) - used
		}
	}
	if !req.DisableImages && count > 0 {
		*options.ImageOptions = sectionImageOptions(req, state, sections, count)
	}
	for _, section := range outline {
		if value, ok := state.ContentGenerationPlans[section.NodeID]; ok {
			if raw, err := json.Marshal(value); err == nil {
				var saved content.SectionPlanState
				if json.Unmarshal(raw, &saved) == nil && saved.Version == content.SectionPlanVersion {
					options.Existing[section.NodeID] = saved
				}
			}
		}
	}
	return options, nil
}

func (h *Content) contentPlanningObserver(tenant, project, owner string) func(context.Context, string, int, map[string]content.SectionPlanState, *imageplan.Plan, string) error {
	return func(ctx context.Context, taskID string, total int, plans map[string]content.SectionPlanState, images *imageplan.Plan, htmlTypes string) error {
		var imagePlan *service.ContentImagePlan
		if images != nil {
			imagePlan = &service.ContentImagePlan{Plan: *images, HTMLTypes: htmlTypes}
		}
		task, current, err := h.planSvc.PersistContentPlanning(ctx, tenant, project, taskID, total, plans, imagePlan)
		if err != nil {
			return err
		}
		patch := map[string]any{"contentGenerationTask": task}
		if current != nil {
			patch["contentGenerationPlans"] = current
		}
		h.publishContentTask(tenant, owner, project, map[string]any{"task": task, "technicalPlanPatch": patch})
		return nil
	}
}

func (h *Content) contentRestorationObserver(tenant, project, owner string) func(context.Context, string, bool) error {
	return func(ctx context.Context, taskID string, complete bool) error {
		task, err := h.planSvc.PersistContentRestorationProgress(ctx, tenant, project, taskID, complete)
		if err != nil {
			return err
		}
		h.publishContentTask(tenant, owner, project, map[string]any{
			"task": task, "technicalPlanPatch": map[string]any{"contentGenerationTask": task},
		})
		return nil
	}
}
