package service

import (
	"math"
	"strings"
)

// ChapterResponses propagates a chapter assignment to its writable descendants.
// Explicit links take precedence over a literal title match.
type ChapterResponse struct {
	Points []TechnicalScoringPoint
	Words  int
}

func (s *PlanState) ChapterResponses(total int) map[string]ChapterResponse {
	indexed := make(map[string]OutlineNode, len(s.Outline))
	parents := map[string]bool{}
	for _, node := range s.Outline {
		indexed[node.NodeID] = node
		if node.ParentNodeID != nil {
			parents[*node.ParentNodeID] = true
		}
	}
	points := s.ReviewedTechnicalScoringPoints()
	result := make(map[string]ChapterResponse)
	counts := map[string]int{}
	leaves := []string{}
	for _, node := range s.Outline {
		if parents[node.NodeID] || (node.ContentMode != nil && *node.ContentMode != "" && *node.ContentMode != "ai-generate") {
			continue
		}
		leaves = append(leaves, node.NodeID)
		ids := map[string]bool{}
		titles := []string{}
		for n := node; n.NodeID != "" && !ids[n.NodeID]; {
			ids[n.NodeID] = true
			if n.ExternalID != "" {
				ids[n.ExternalID] = true
			}
			titles = append(titles, n.Title)
			if n.ParentNodeID == nil {
				break
			}
			n = indexed[*n.ParentNodeID]
		}
		path := strings.Join(titles, " / ")
		item := ChapterResponse{}
		for _, p := range points {
			links := s.SchemeReview.Links[p.ID]
			hit := len(links) == 0 && len([]rune(p.Title)) >= 3 && strings.Contains(path, p.Title)
			for _, id := range links {
				hit = hit || ids[id]
			}
			if hit {
				item.Points = append(item.Points, p)
				counts[p.ID]++
			}
		}
		result[node.NodeID] = item
	}
	if total < len(leaves) || len(leaves) == 0 {
		return result
	}
	weights := map[string]float64{}
	sum := 0.0
	for _, id := range leaves {
		for _, p := range result[id].Points {
			if p.Weight != nil && *p.Weight > 0 {
				weights[id] += *p.Weight / float64(counts[p.ID])
			}
		}
		sum += weights[id]
	}
	if sum == 0 {
		return result
	}
	// Reserve a baseline for unscored mandatory sections. Split the rest by weight.
	allocated := 0
	share := 0.0
	for i, id := range leaves {
		share += .6/float64(len(leaves)) + .4*weights[id]/sum
		next := int(math.Round(share*float64(total-len(leaves)))) + i + 1
		item := result[id]
		item.Words = next - allocated
		result[id] = item
		allocated = next
	}
	return result
}
