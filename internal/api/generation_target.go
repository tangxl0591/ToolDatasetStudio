package api

import "fmt"

// 单次生成总目标上限（模板与 AI 共用）。
const maxGenerationTarget = 5000

// resolveGenerationTarget 换算生成总目标。
// target_per_tool > 0 时按「每 Tool 条数 × 已选 Tool 数」换算，并优先于
// target_count（两者同时传以 target_per_tool 为准）；否则用 target_count。
// 返回总目标与错误说明（errMsg 非空表示输入不合法）。
func resolveGenerationTarget(targetCount, targetPerTool, selectedToolCount int) (int, string) {
	if targetPerTool < 0 {
		return 0, "target_per_tool 不能为负数"
	}
	if targetPerTool > 0 {
		if selectedToolCount <= 0 {
			return 0, "按每个 Tool 生成时请至少选择一个 Tool（仅生成负样本/拒绝样本请改用按总数）"
		}
		total := targetPerTool * selectedToolCount
		if total > maxGenerationTarget {
			return 0, fmt.Sprintf(
				"按每个 Tool %d 条 × 已选 %d 个 Tool = %d 条，超过单次上限 %d 条，请减小每 Tool 条数或少选 Tool",
				targetPerTool, selectedToolCount, total, maxGenerationTarget)
		}
		return total, ""
	}
	if targetCount <= 0 || targetCount > maxGenerationTarget {
		return 0, fmt.Sprintf("target_count 必须在 1 到 %d 之间", maxGenerationTarget)
	}
	return targetCount, ""
}
