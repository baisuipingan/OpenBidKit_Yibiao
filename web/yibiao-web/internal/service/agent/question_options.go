package agent

import (
	"fmt"
	"slices"
)

// QuestionOptions converts sidecar options for both live events and reloads.
func QuestionOptions(labels []string, defaultAnswer, customOption string) ([]map[string]any, string) {
	options := make([]map[string]any, 0, len(labels)+1)
	recommended := ""
	if len(labels) > 0 {
		recommended = labels[0]
		if slices.Contains(labels, defaultAnswer) {
			recommended = defaultAnswer
		}
	}
	for i, label := range labels {
		options = append(options, map[string]any{
			"id": fmt.Sprintf("opt-%d", i+1), "label": label, "description": "",
			"recommended": label == recommended, "custom": false,
		})
	}
	if customOption == "" && len(options) == 0 {
		customOption = "自行输入"
	}
	if customOption != "" {
		options = append(options, map[string]any{
			"id": "custom", "label": customOption, "description": "",
			"recommended": false, "custom": true,
		})
	}
	return options, recommended
}
