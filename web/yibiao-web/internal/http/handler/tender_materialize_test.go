package handler

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/patrick/yibiao-web/internal/service"
)

type stubTenderSource struct {
	content string
	err     error
}

func (s *stubTenderSource) ReadTenderMarkdown(ctx context.Context, tenantID, projectID string) (string, error) {
	return s.content, s.err
}

func TestMaterializeTenderMarkdownFromArtifact(t *testing.T) {
	src := &stubTenderSource{content: "# 招标文件\n正文"}
	got, cleanup, err := MaterializeTenderMarkdown(context.Background(), src, "t", "p")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	data, err := os.ReadFile(got)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "# 招标文件\n正文" {
		t.Fatalf("content=%q", data)
	}
}

func TestMaterializeTenderMarkdownMissingArtifact(t *testing.T) {
	src := &stubTenderSource{err: service.ErrTenderNotFound}
	_, cleanup, err := MaterializeTenderMarkdown(context.Background(), src, "t", "p")
	cleanup()
	if !errors.Is(err, ErrMissingTender) {
		t.Fatalf("err=%v", err)
	}
}

func TestMaterializeTenderMarkdownNilSource(t *testing.T) {
	_, cleanup, err := MaterializeTenderMarkdown(context.Background(), nil, "t", "p")
	cleanup()
	if !errors.Is(err, ErrMissingTender) {
		t.Fatalf("err=%v", err)
	}
}
