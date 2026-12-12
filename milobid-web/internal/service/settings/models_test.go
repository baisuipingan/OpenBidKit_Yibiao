package settings

import (
	"context"
	"testing"
)

func TestFetchModelInfoEmptyName(t *testing.T) {
	result, err := FetchModelInfo(context.Background(), "  ")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.Success || result.Message != "请先填写文本模型名称" {
		t.Fatalf("unexpected result: %+v", result)
	}
}

func TestFetchModelInfoGuidesManualConfiguration(t *testing.T) {
	t.Parallel()
	result, err := FetchModelInfo(context.Background(), "deepseek-v4.1-flash")
	if err != nil {
		t.Fatal(err)
	}
	if result.Success || result.Model != nil || result.ModelName != "deepseek-v4.1-flash" || result.Message != "请根据所选服务商的模型说明手动填写高级参数" {
		t.Fatalf("unexpected model information response: %+v", result)
	}
}
