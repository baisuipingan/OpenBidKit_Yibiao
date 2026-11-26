package image

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	stdimage "image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/patrick/yibiao-web/internal/service/settings"
	"github.com/patrick/yibiao-web/internal/service/storage"
)

func TestRenderUsesSavedImageProtocol(t *testing.T) {
	var pngData bytes.Buffer
	if err := png.Encode(&pngData, stdimage.NewRGBA(stdimage.Rect(0, 0, 2, 3))); err != nil {
		t.Fatal(err)
	}
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Size  string `json:"size"`
			Ratio string `json:"ratio"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Size != "2K" || body.Ratio != "16:9" {
			t.Errorf("figure did not use the saved Agnes profile: %+v %v", body, err)
		}
		fmt.Fprintf(w, "{\"data\":[{\"b64_json\":%q}]}", base64.StdEncoding.EncodeToString(pngData.Bytes()))
	}))
	defer fixture.Close()
	svc := &Service{model: func(ctx context.Context, tenant string) (settings.ImageModel, error) {
		return settings.ImageModel{Provider: "agnes", BaseURL: fixture.URL, APIKey: "fixture-key",
			Model: "agnes-image-2.1-flash", Size: "2K", Ratio: "16:9", RequestMode: "normal",
			Test: settings.ImageModelTest{Status: "available"}}, nil
	}}
	result, err := svc.Render(t.Context(), Request{Scope: storage.Scope{TenantID: "fixture"}, FigureID: "fixture",
		Generation: GenerationAI, Prompt: "fixture figure", ImageSize: "1536x1024"})
	if err != nil || result == nil || !bytes.Equal(result.Data, pngData.Bytes()) || result.Format.MimeType != "image/png" {
		t.Fatalf("could not render with the saved image protocol: %v", err)
	}
}
