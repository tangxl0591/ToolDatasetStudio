package api

import (
	"fmt"
	"testing"

	"tooldatasetstudio/internal/model"
)

func makeCandidates(tools, perTool int) []exportCandidate {
	cands := []exportCandidate{}
	id := uint(1)
	for t := 0; t < tools; t++ {
		tool := &model.Tool{Name: fmt.Sprintf("tool_%02d", t)}
		for i := 0; i < perTool; i++ {
			text := fmt.Sprintf("tool %d sample %d", t, i)
			cands = append(cands, exportCandidate{
				sample:     model.Sample{ID: id, UserText: text, NormalizedText: text},
				targetTool: tool,
			})
			id++
		}
	}
	return cands
}

// 正式配方规模：82 个动作 Tool × 40 条，90/5/5 时每个 Tool 都应进
// validation 与 test（纯随机划分平均漏约 11 个）。
func TestSplitCandidatesStratifiedCoverage(t *testing.T) {
	cands := makeCandidates(82, 40)
	splits, warnings := splitCandidates(cands, splitRatios{Train: 90, Validation: 5, Test: 5}, 42)
	if len(warnings) != 0 {
		t.Fatalf("不应有 warnings，得到 %v", warnings)
	}
	total := 0
	for _, name := range splitNames {
		total += len(splits[name])
		seen := map[string]int{}
		for _, c := range splits[name] {
			seen[c.targetTool.Name]++
		}
		if len(seen) != 82 {
			t.Fatalf("%s 只覆盖 %d/82 个 Tool", name, len(seen))
		}
		for tool, n := range seen {
			if name != "train" && n != 2 {
				t.Fatalf("%s 中 %s 有 %d 条，期望 2 条", name, tool, n)
			}
		}
	}
	if total != len(cands) {
		t.Fatalf("划分后总数 %d，期望 %d", total, len(cands))
	}
}

// 同一规范化文本只进一个 split，且同种子可复现。
func TestSplitCandidatesNoLeakageAndReproducible(t *testing.T) {
	cands := makeCandidates(10, 20)
	// 注入同文本重复样本（不同 ID）。
	for i := 0; i < 10; i++ {
		dup := cands[i*20]
		dup.sample.ID = uint(1000 + i)
		cands = append(cands, dup)
	}
	a, _ := splitCandidates(cands, splitRatios{Train: 80, Validation: 10, Test: 10}, 7)
	b, _ := splitCandidates(cands, splitRatios{Train: 80, Validation: 10, Test: 10}, 7)
	where := map[string]string{}
	for _, name := range splitNames {
		if len(a[name]) != len(b[name]) {
			t.Fatalf("同种子划分不一致: %s %d vs %d", name, len(a[name]), len(b[name]))
		}
		for i, c := range a[name] {
			if b[name][i].sample.ID != c.sample.ID {
				t.Fatalf("同种子划分顺序不一致: %s[%d]", name, i)
			}
			if prev, ok := where[c.sample.NormalizedText]; ok && prev != name {
				t.Fatalf("同文本跨 split 泄漏: %q 在 %s 和 %s", c.sample.NormalizedText, prev, name)
			}
			where[c.sample.NormalizedText] = name
		}
	}
}

// 样本太少的 Tool 应在 warnings 里点名，而不是静默缺席。
func TestSplitCandidatesSmallStratumWarning(t *testing.T) {
	cands := makeCandidates(1, 3)
	_, warnings := splitCandidates(cands, splitRatios{Train: 90, Validation: 5, Test: 5}, 1)
	if len(warnings) == 0 {
		t.Fatal("小样本 Tool 应产生 warning")
	}
}

// hard 范围：约 10 个、含目标与两个 control、同类别优先、同种子可复现、
// 目标位置不固定在第一位（避免模型学位置捷径）。
func TestSampleToolsHardScope(t *testing.T) {
	tools := []model.Tool{}
	defByID := map[uint]openAITool{}
	addTool := func(id uint, name, category string) {
		tools = append(tools, model.Tool{ID: id, Name: name, Category: category})
		var def openAITool
		def.Function.Name = name
		defByID[id] = def
	}
	for i := 0; i < 20; i++ {
		addTool(uint(i+1), fmt.Sprintf("wifi_%02d", i), "Wi-Fi")
	}
	for i := 0; i < 20; i++ {
		addTool(uint(100+i), fmt.Sprintf("app_%02d", i), "App")
	}
	addTool(201, controlRejectTool, "Control")
	addTool(202, controlClarificationTool, "Control")
	controlDefs := []openAITool{defByID[201], defByID[202]}
	target := tools[0]
	firstCount := 0
	for sampleID := uint(1); sampleID <= 40; sampleID++ {
		cand := exportCandidate{sample: model.Sample{ID: sampleID}, targetTool: &target}
		defs := sampleTools(cand, "hard", 42, tools, nil, defByID, controlDefs)
		if len(defs) != 10 {
			t.Fatalf("hard 应为 10 个 Tool，得到 %d", len(defs))
		}
		names := map[string]bool{}
		sameCategory := 0
		for _, def := range defs {
			names[def.Function.Name] = true
			if len(def.Function.Name) >= 5 && def.Function.Name[:5] == "wifi_" {
				sameCategory++
			}
		}
		if !names[target.Name] || !names[controlRejectTool] || !names[controlClarificationTool] {
			t.Fatalf("hard 缺目标或 control: %v", names)
		}
		if sameCategory != 8 { // 目标 + 7 个同类别
			t.Fatalf("同类别应为 8 个，得到 %d", sameCategory)
		}
		if defs[0].Function.Name == target.Name {
			firstCount++
		}
		again := sampleTools(cand, "hard", 42, tools, nil, defByID, controlDefs)
		for i := range defs {
			if defs[i].Function.Name != again[i].Function.Name {
				t.Fatal("同种子 hard 顺序应可复现")
			}
		}
	}
	if firstCount == 40 {
		t.Fatal("目标 Tool 不应永远排第一位")
	}
	// control 目标：两个 control + 8 个动作 Tool。
	reject := tools[len(tools)-2]
	cand := exportCandidate{sample: model.Sample{ID: 1}, targetTool: &reject}
	defs := sampleTools(cand, "hard", 42, tools, nil, defByID, controlDefs)
	if len(defs) != 10 {
		t.Fatalf("control 目标 hard 应为 10 个，得到 %d", len(defs))
	}
}
