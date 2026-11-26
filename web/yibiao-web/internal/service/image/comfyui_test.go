package image

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	stdimage "image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/patrick/yibiao-web/internal/service/settings"
)

const comfyTemplate = `{
  "2":{"class_type":"CLIPTextEncode","inputs":{"text":"replace me"}},
  "3":{"class_type":"CLIPTextEncode","inputs":{"text":"negative fixture"}},
  "4":{"class_type":"EmptySD3LatentImage","inputs":{"width":1024,"height":1024}},
  "5":{"class_type":"KSamplerAdvanced","inputs":{"positive":[2,0],"negative":["3",0],"noise_seed":["8",0]}},
  "7":{"class_type":"SaveImage","inputs":{"filename_prefix":"ignored"}},
  "8":{"class_type":"Seed","inputs":{"seed":123}}
}`

func TestComfyUIWorkflowExecution(t *testing.T) {
	var artifact bytes.Buffer
	if err := png.Encode(&artifact, stdimage.NewRGBA(stdimage.Rect(0, 0, 2, 3))); err != nil {
		t.Fatal(err)
	}
	for _, source := range []string{"manual", "history", "checkpoint"} {
		t.Run(source, func(t *testing.T) {
			var calls []string
			var polls int
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls = append(calls, r.Method+" "+r.URL.Path)
				if r.Header.Get("Authorization") != "" {
					t.Error("ComfyUI request unexpectedly sent a credential")
				}
				switch r.URL.Path {
				case "/fixture/history":
					if r.URL.Query().Get("max_items") != "50" {
						t.Error("history did not limit results")
					}
					if source == "history" {
						fmt.Fprintf(w, `{"new":{"prompt":[1,"new",%s,{}],"status":{"status_str":"success","messages":[["execution_success",{"timestamp":50}]]}},"old":{"prompt":[0,%s],"status":{"status_str":"success","messages":[["execution_start",{"timestamp":22}]]}},"failed":{"prompt":[0,%s],"status":{"status_str":"error","messages":[["execution_start",{"timestamp":90}]]}}}`, comfyTemplate, strings.ReplaceAll(comfyTemplate, "negative fixture", "wrong"), comfyTemplate)
					} else {
						fmt.Fprint(w, "{}")
					}
				case "/fixture/object_info":
					fmt.Fprint(w, `{"CheckpointLoaderSimple":{"input":{"required":{"ckpt_name":[["fixture.safetensors"],{}]}}}}`)
				case "/fixture/prompt":
					var request struct{ Prompt comfyWorkflow }
					if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
						t.Errorf("invalid workflow request: %v", err)
						w.WriteHeader(400)
						return
					}
					nodes := request.Prompt
					if nodes["2"].Inputs["text"] != "fixture prompt" || nodes["4"].Inputs["width"] != 1536.0 ||
						nodes["4"].Inputs["height"] != 1024.0 || nodes["7"].Inputs["filename_prefix"] != "yibiao" {
						t.Error("request did not apply prompt, dimensions and filename")
					}
					if source == "checkpoint" {
						if nodes["1"].Inputs["ckpt_name"] != "fixture.safetensors" {
							t.Error("wrong checkpoint")
						}
						if seed, _ := nodes["5"].Inputs["seed"].(float64); seed < 0 || seed > 4294967295 {
							t.Error("invalid seed")
						}
					} else if nodes["3"].Inputs["text"] != "negative fixture" || comfyLinkID(nodes["5"].Inputs["noise_seed"]) != "8" {
						t.Error("negative prompt or linked seed changed")
					}
					fmt.Fprint(w, `{"prompt_id":"fixture-id"}`)
				case "/fixture/history/fixture-id":
					polls++
					switch polls {
					case 1:
						w.WriteHeader(503)
					case 2:
						fmt.Fprint(w, "{}")
					default:
						fmt.Fprint(w, `{"fixture-id":{"status":{"status_str":"success","completed":true},"outputs":{"7":{"images":[{"filename":"测试图 1.png","subfolder":"a & b","type":"output"}]}}}}`)
					}
				case "/fixture/view":
					query := r.URL.Query()
					if query.Get("filename") != "测试图 1.png" || query.Get("subfolder") != "a & b" || query.Get("type") != "output" {
						t.Error("wrong image download query")
					}
					_, _ = w.Write(artifact.Bytes())
				default:
					t.Errorf("unexpected endpoint %s", r.URL)
					w.WriteHeader(404)
				}
			}))
			defer server.Close()
			manual := ""
			if source == "manual" {
				manual = `{"prompt":` + comfyTemplate + `}`
			}
			client := comfyClient{base: server.URL + "/fixture", http: server.Client()}
			data, err := client.generate(t.Context(), manual, " fixture prompt ", "1536 × 1024", time.Millisecond)
			if err != nil || !bytes.Equal(data, artifact.Bytes()) || polls != 3 {
				t.Fatalf("unexpected output: %v, %d polls", err, polls)
			}
			wantPrefix := []string{"POST /fixture/prompt"}
			switch source {
			case "history":
				wantPrefix = append([]string{"GET /fixture/history"}, wantPrefix...)
			case "checkpoint":
				wantPrefix = append([]string{"GET /fixture/history", "GET /fixture/object_info"}, wantPrefix...)
			}
			if !strings.HasPrefix(strings.Join(calls, ","), strings.Join(wantPrefix, ",")) {
				t.Fatalf("unexpected workflow discovery calls: %v", calls)
			}
		})
	}
}

func TestComfyUITerminalAndCancellation(t *testing.T) {
	for _, scenario := range []struct{ name, reply, want string }{
		{"error", `{"id":{"status":{"status_str":"error","messages":[["execution_error",{"exception_message":"fixture failure"}]]}}}`, "fixture failure"},
		{"empty", `{"id":{"status":{"status_str":"success","completed":true},"outputs":{}}}`, "未输出图片"},
		{"cancel", "{}", ""},
		{"no prompt ID", "", "未返回有效任务 ID"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			polled := make(chan struct{}, 1)
			submissions := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/prompt":
					submissions++
					if scenario.reply == "" {
						fmt.Fprint(w, "{}")
						return
					}
					fmt.Fprint(w, `{"prompt_id":"id"}`)
				case "/history/id":
					fmt.Fprint(w, scenario.reply)
					select {
					case polled <- struct{}{}:
					default:
					}
				default:
					t.Errorf("unexpected endpoint %s", r.URL)
					w.WriteHeader(404)
				}
			}))
			defer server.Close()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if scenario.name == "cancel" {
				go func() {
					select {
					case <-polled:
						cancel()
					case <-ctx.Done():
					}
				}()
			}
			_, err := GenerateConfiguredImage(ctx, "tenant", settings.ImageModel{
				Provider: "comfyui", BaseURL: server.URL, Workflow: comfyTemplate,
			}, "fixture", "1024x1024")
			if scenario.name == "cancel" {
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("expected cancellation, found %v", err)
				}
			} else if err == nil || !strings.Contains(err.Error(), scenario.want) {
				t.Fatalf("expected %q, found %v", scenario.want, err)
			}
			if submissions != 1 {
				t.Fatalf("submitted %d times", submissions)
			}
		})
	}
}

func TestManualComfyUIWorkflowRequiresPositiveText(t *testing.T) {
	for _, raw := range []string{`"malformed"`, `{"nodes":[]}`, strings.ReplaceAll(comfyTemplate, `"class_type":"CLIPTextEncode","inputs":{"text":"replace me"}`, `"class_type":"LoadImage","inputs":{}`)} {
		workflow := parseComfyWorkflow([]byte(raw))
		if err := workflow.prepare("fixture", "1K"); err == nil {
			t.Fatal("accepted a workflow without a positive text encoder")
		}
	}
}
