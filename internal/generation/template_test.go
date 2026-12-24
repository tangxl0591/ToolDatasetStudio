package generation

import (
	"fmt"
	"testing"

	"tooldatasetstudio/internal/model"
)

// 目标数量小于「Tool × 语言 × 类型」桶数时，候选池前段也应先覆盖全部 Tool，
// 而不是把前一半 Tool 的各种语言/类型生成完才轮到后面的 Tool。
func TestGenerateCoversAllToolsFirst(t *testing.T) {
	const toolCount = 84
	tools := make([]model.Tool, toolCount)
	for i := range tools {
		tools[i] = model.Tool{
			ID:          uint(i + 1),
			Name:        fmt.Sprintf("tool_%02d", i+1),
			Description: "test tool",
			SchemaJSON:  `{"type":"object","properties":{"enabled":{"type":"boolean"}},"required":["enabled"]}`,
		}
	}
	res := Generate(Request{
		Tools:       tools,
		Languages:   []string{"zh", "en", "mixed"},
		SampleTypes: []string{"standard", "colloquial", "concise", "boundary"},
	})
	if len(res.Candidates) < 420 {
		t.Fatalf("候选池太小: %d", len(res.Candidates))
	}
	seen := map[string]bool{}
	for _, c := range res.Candidates[:420] {
		seen[c.ToolName] = true
	}
	if len(seen) != toolCount {
		t.Fatalf("前 420 条只覆盖 %d 个 Tool，期望 %d 个", len(seen), toolCount)
	}
}
