package image

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

type comfyNode struct {
	Class  string          `json:"class_type"`
	Inputs map[string]any  `json:"inputs"`
	Meta   json.RawMessage `json:"_meta,omitempty"`
}
type comfyWorkflow map[string]*comfyNode

func parseComfyWorkflow(raw []byte) comfyWorkflow {
	var wrapper struct{ Prompt json.RawMessage }
	if err := json.Unmarshal(raw, &wrapper); err != nil {
		return nil
	}
	if len(wrapper.Prompt) > 0 && strings.HasPrefix(strings.TrimSpace(string(wrapper.Prompt)), "{") {
		raw = wrapper.Prompt
	}
	var workflow comfyWorkflow
	if json.Unmarshal(raw, &workflow) != nil {
		return nil
	}
	return workflow
}

func (workflow comfyWorkflow) nodes() (sampler, latent, save *comfyNode, encoders []string) {
	ids := make([]string, 0, len(workflow))
	for id := range workflow {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		left, right := ids[i], ids[j]
		a, aErr := strconv.ParseUint(left, 10, 32)
		b, bErr := strconv.ParseUint(right, 10, 32)
		if aErr == nil && bErr == nil && a != b {
			return a < b
		}
		if (aErr == nil) != (bErr == nil) {
			return aErr == nil
		}
		return left < right
	})
	for _, id := range ids {
		node := workflow[id]
		if node == nil {
			continue
		}
		switch node.Class {
		case "KSampler", "KSamplerAdvanced":
			if sampler == nil {
				sampler = node
			}
		case "EmptyLatentImage", "EmptySD3LatentImage":
			if latent == nil {
				latent = node
			}
		case "SaveImage":
			if save == nil {
				save = node
			}
		case "CLIPTextEncode":
			encoders = append(encoders, id)
		}
	}
	return
}

func comfyLinkID(value any) string {
	link, ok := value.([]any)
	if !ok || len(link) == 0 {
		return ""
	}
	switch id := link[0].(type) {
	case string:
		return id
	case float64:
		return strconv.FormatFloat(id, 'f', -1, 64)
	default:
		return ""
	}
}

func comfyInput(node *comfyNode) map[string]any {
	if node.Inputs == nil {
		node.Inputs = make(map[string]any)
	}
	return node.Inputs
}

func (workflow comfyWorkflow) prepare(prompt, size string) error {
	sampler, latent, save, encoders := workflow.nodes()
	if sampler == nil || latent == nil || len(encoders) == 0 {
		return errors.New("ComfyUI 工作流需要 KSampler、CLIPTextEncode 与 Empty Latent 节点")
	}
	if prompt = strings.TrimSpace(prompt); prompt == "" {
		return errors.New("生图提示词为空")
	}
	negative := comfyLinkID(sampler.Inputs["negative"])
	positive := comfyLinkID(sampler.Inputs["positive"])
	textNode := workflow[positive]
	if positive == negative || textNode == nil || textNode.Class != "CLIPTextEncode" {
		textNode = nil
		for _, id := range encoders {
			if id == negative {
				continue
			}
			node := workflow[id]
			if textNode == nil {
				textNode = node
			}
			if text, _ := node.Inputs["text"].(string); strings.TrimSpace(text) == "" {
				textNode = node
				break
			}
		}
	}
	if textNode == nil {
		return errors.New("ComfyUI 工作流缺少可用的正向 CLIPTextEncode 节点")
	}
	comfyInput(textNode)["text"] = prompt
	width, height := comfySize(size)
	comfyInput(latent)["width"], comfyInput(latent)["height"] = width, height
	for _, name := range []string{"seed", "noise_seed"} {
		switch sampler.Inputs[name].(type) {
		case float64, int:
			var value [4]byte
			if _, err := rand.Read(value[:]); err != nil {
				return err
			}
			sampler.Inputs[name] = binary.BigEndian.Uint32(value[:])
			break
		}
	}
	if save != nil {
		comfyInput(save)["filename_prefix"] = "milobid"
	}
	return nil
}

func comfySize(size string) (int, int) {
	normalized := strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return -1
		case r == '×' || r == '✕' || r == 'X':
			return 'x'
		default:
			return unicode.ToLower(r)
		}
	}, size)
	if left, right, found := strings.Cut(normalized, "x"); found {
		w, wErr := strconv.Atoi(left)
		h, hErr := strconv.Atoi(right)
		valid := func(value int) bool { return value >= 64 && value <= 8192 && value%8 == 0 }
		if wErr == nil && hErr == nil && valid(w) && valid(h) {
			return w, h
		}
	}
	switch normalized {
	case "512":
		return 512, 512
	case "2k":
		return 2048, 2048
	case "4k":
		return 4096, 4096
	default:
		return 1024, 1024
	}
}

func comfyCheckpointWorkflow(checkpoint string) comfyWorkflow {
	loader := func(class string, inputs map[string]any) *comfyNode {
		return &comfyNode{Class: class, Inputs: inputs}
	}
	return comfyWorkflow{
		"1": loader("CheckpointLoaderSimple", map[string]any{"ckpt_name": checkpoint}),
		"2": loader("CLIPTextEncode", map[string]any{"text": "", "clip": []any{"1", 1}}),
		"3": loader("CLIPTextEncode", map[string]any{"text": "", "clip": []any{"1", 1}}),
		"4": loader("EmptyLatentImage", map[string]any{"width": 1024, "height": 1024, "batch_size": 1}),
		"5": loader("KSampler", map[string]any{"model": []any{"1", 0}, "positive": []any{"2", 0}, "negative": []any{"3", 0},
			"latent_image": []any{"4", 0}, "seed": 0, "steps": 20, "cfg": 7, "sampler_name": "euler", "scheduler": "normal", "denoise": 1}),
		"6": loader("VAEDecode", map[string]any{"samples": []any{"5", 0}, "vae": []any{"1", 2}}),
		"7": loader("SaveImage", map[string]any{"images": []any{"6", 0}, "filename_prefix": "milobid"}),
	}
}
