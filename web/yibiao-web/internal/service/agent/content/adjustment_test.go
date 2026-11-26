package content

import (
	"os"
	"strings"
	"testing"

	"github.com/patrick/yibiao-web/internal/service/openxml"
)

func TestSectionAdjustmentPreservesOriginalImageSequence(t *testing.T) {
	a := originalImagePrefix + strings.Repeat("a", 64) + ".png"
	b := originalImagePrefix + strings.Repeat("b", 64) + ".jpeg"
	c := originalImagePrefix + strings.Repeat("c", 64) + ".png"
	generated := "figures/generated.png"
	figure := func(ref string) string {
		return `<figure data-yb-size="wide" data-yb-fit="contain"><img data-yb-asset-ref="` + ref + `" alt="图片"></figure>` + "\n"
	}
	before := "<p>原正文</p>\n" + figure(a) + figure(generated) + figure(b) + figure(a)
	current := openxml.RestrictedBodyPrefix + before
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	for _, tc := range []struct {
		name    string
		result  string
		wantErr bool
	}{
		{"generated image may be removed", "<p>新正文</p>" + figure(a) + figure(b) + figure(a), false},
		{"original occurrence removed", "<p>新正文</p>" + figure(a) + figure(b), true},
		{"original occurrence duplicated", "<p>新正文</p>" + figure(a) + figure(b) + figure(a) + figure(a), true},
		{"affected order", "<p>新正文</p>" + figure(b) + figure(a) + figure(a), true},
		{"foreign original", "<p>新正文</p>" + figure(a) + figure(c) + figure(a), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := root.WriteFile(SectionAdjustmentOutputFile, []byte(tc.result), 0600); err != nil {
				t.Fatal(err)
			}
			// Unmarked stored sections can also contain legacy rendered figure blocks.
			for _, saved := range []string{current, before} {
				if !SectionHasOriginalImages(saved) {
					t.Fatal("valid original images were not detected")
				}
				body, err := ReadSectionAdjustment(root, saved)
				if tc.wantErr {
					if err == nil || !strings.Contains(err.Error(), "原方案图片") || body.Content != "" {
						t.Fatalf("unexpected validation result: %+v, %v", body, err)
					}
					continue
				}
				if err != nil || !strings.Contains(body.Content, "新正文") {
					t.Fatalf("valid adjustment lost: %+v, %v", body, err)
				}
			}
		})
	}
	if SectionHasOriginalImages(openxml.RestrictedBodyPrefix + figure(generated)) {
		t.Fatal("generated image incorrectly marked as original")
	}
}
