<template>
  <div>
    <div class="toolbar">
      <h2 class="page-title">数据生成</h2>
      <ProjectPicker v-model="projectId" @loaded="onProjectsLoaded" />
    </div>

    <el-alert v-if="error" type="error" :title="error" show-icon :closable="false" class="block" />
    <el-empty v-if="projectsLoaded && projects.length === 0" description="还没有项目">
      <el-button type="primary" @click="$router.push('/projects')">去创建项目</el-button>
    </el-empty>

    <el-card v-else shadow="never" class="block">
      <template #header>模板生成（无需 API Key）</template>
      <el-form label-width="120px">
        <el-form-item label="选择 Tool">
          <div class="tool-picker">
            <el-select
              v-model="selectedToolIds"
              multiple
              filterable
              collapse-tags
              collapse-tags-tooltip
              :max-collapse-tags="3"
              placeholder="可多选；仅生成负样本时可不选"
              class="tool-select"
              :disabled="tools.length === 0"
            >
              <el-option-group
                v-for="group in groupedTools"
                :key="group.category"
                :label="`${group.category}（${group.items.length} 个）`"
              >
                <el-option
                  v-for="tool in group.items"
                  :key="tool.id"
                  :label="`${tool.name}（已有 ${tool.sample_count} 条样本）`"
                  :value="tool.id"
                />
              </el-option-group>
            </el-select>
            <el-button :disabled="tools.length === 0" @click="selectAllTools">全选</el-button>
            <el-button :disabled="selectedToolIds.length === 0" @click="clearTools">清空</el-button>
          </div>
          <div class="tool-count">已选 {{ selectedToolIds.length }} / 共 {{ tools.length }} 个 Tool</div>
          <div v-if="projectId && tools.length === 0" class="hint">
            该项目暂无 Tool，请先到 Tools 页新建或导入；负样本可不选 Tool 直接生成。
          </div>
        </el-form-item>
        <el-form-item label="语言">
          <el-checkbox-group v-model="languages">
            <el-checkbox value="zh">中文</el-checkbox>
            <el-checkbox value="en">英文</el-checkbox>
            <el-checkbox value="mixed">中英混合</el-checkbox>
          </el-checkbox-group>
        </el-form-item>
        <el-form-item label="样本类型">
          <el-checkbox-group v-model="sampleTypes">
            <el-checkbox value="standard">标准命令</el-checkbox>
            <el-checkbox value="colloquial">口语表达</el-checkbox>
            <el-checkbox value="concise">简短命令</el-checkbox>
            <el-checkbox value="boundary">边界值</el-checkbox>
            <el-checkbox value="negative">负样本</el-checkbox>
          </el-checkbox-group>
          <div class="hint">
            负样本为无关请求/不支持功能类文本，内部保存为 user + assistant 文本回复；
            数据集导出时转换为 reject_request 调用（项目需有该 Tool）。
          </div>
        </el-form-item>
        <el-form-item label="目标数量">
          <el-input-number v-model="targetCount" :min="1" :max="5000" />
          <span class="hint">模板与参数组合不足时如实报告实际生成数，不重复凑数。</span>
        </el-form-item>
        <el-form-item label="自定义模板">
          <el-input
            v-model="customTemplatesText"
            type="textarea"
            :rows="5"
            placeholder="每行一条，使用 {参数名} 占位符，例如：&#10;麻烦把 Wi-Fi {enabled} 一下&#10;请将亮度设置为 {level}"
          />
          <div class="hint">可用占位符：参数名、{tool_name}、{tool_description}、{category}。布尔参数会渲染为开启/关闭或 on/off。</div>
        </el-form-item>
        <el-form-item>
          <el-button type="primary" :loading="generating" :disabled="!projectId" @click="generate">
            开始生成
          </el-button>
          <el-button :disabled="!projectId" @click="goSamples">查看样本</el-button>
          <el-button :disabled="!projectId" @click="goReview">去审核</el-button>
        </el-form-item>
      </el-form>
    </el-card>

    <el-card v-if="task" shadow="never" class="block">
      <template #header>
        <span>生成任务 #{{ task.id }}</span>
        <el-tag :type="taskTagType" class="task-tag">{{ taskStatusLabel }}</el-tag>
      </template>
      <el-descriptions :column="4" border>
        <el-descriptions-item label="目标数量">{{ task.requested_count }}</el-descriptions-item>
        <el-descriptions-item label="成功生成">{{ task.success_count }}</el-descriptions-item>
        <el-descriptions-item label="跳过重复">{{ task.skipped_count }}</el-descriptions-item>
        <el-descriptions-item label="失败">{{ task.failed_count }}</el-descriptions-item>
        <el-descriptions-item label="候选容量">{{ task.config.capacity ?? '—' }}</el-descriptions-item>
        <el-descriptions-item label="开始时间">{{ task.started_at ? formatTime(task.started_at) : '—' }}</el-descriptions-item>
        <el-descriptions-item label="完成时间">{{ task.finished_at ? formatTime(task.finished_at) : '—' }}</el-descriptions-item>
      </el-descriptions>
      <el-alert
        v-if="task.error_summary"
        type="warning"
        show-icon
        :closable="false"
        class="block-top"
      >
        <template #title>
          <div class="summary-lines">
            <div v-for="(line, i) in visibleSummaryLines" :key="i">{{ line }}</div>
            <el-button
              v-if="summaryLines.length > summaryPreviewCount"
              link
              type="primary"
              size="small"
              @click="summaryExpanded = !summaryExpanded"
            >
              {{ summaryExpanded ? '收起' : `展开全部（共 ${summaryLines.length} 条）` }}
            </el-button>
          </div>
        </template>
      </el-alert>
      <div class="actions">
        <el-button type="primary" @click="goReview">去审核生成的样本</el-button>
        <el-button @click="goSamples">在样本管理中查看</el-button>
      </div>
    </el-card>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { ElMessage } from 'element-plus'
import {
  api,
  ApiError,
  fetchAllTools,
  formatTime,
  type GenerationTask,
  type Project,
  type Tool,
} from '@/api/client'
import ProjectPicker from '@/components/ProjectPicker.vue'

const router = useRouter()
const projectId = ref<number | null>(null)
const projects = ref<Project[]>([])
const projectsLoaded = ref(false)
const tools = ref<Tool[]>([])
const selectedToolIds = ref<number[]>([])
const languages = ref<string[]>(['zh'])
const sampleTypes = ref<string[]>(['standard'])
const targetCount = ref(50)
const customTemplatesText = ref('')
const generating = ref(false)
const error = ref('')
const task = ref<GenerationTask | null>(null)

// 下拉选项按类别分组，组内保持接口返回顺序。
const groupedTools = computed(() => {
  const groups = new Map<string, Tool[]>()
  for (const tool of tools.value) {
    const list = groups.get(tool.category) ?? []
    list.push(tool)
    groups.set(tool.category, list)
  }
  return [...groups.entries()]
    .sort(([a], [b]) => a.localeCompare(b, 'zh-CN'))
    .map(([category, items]) => ({ category, items }))
})

function selectAllTools() {
  selectedToolIds.value = tools.value.map((t) => t.id)
}

function clearTools() {
  selectedToolIds.value = []
}

// 失败/跳过摘要按行折叠：默认只显示前 2 条，可展开全部，避免文字墙。
// 旧任务的摘要是单行长文本，同样截断预览。
const summaryPreviewCount = 2
const summaryExpanded = ref(false)
const summaryLines = computed(() => {
  const raw = task.value?.error_summary ?? ''
  if (!raw) return []
  const lines = raw.split('\n').map((s) => s.trim()).filter(Boolean)
  if (lines.length === 1 && lines[0].length > 200) {
    return [lines[0].slice(0, 200) + '…', lines[0]]
  }
  return lines
})
const visibleSummaryLines = computed(() => {
  if (summaryExpanded.value) {
    // 旧单行长文本展开时只显示完整原文，不重复预览行。
    const lines = summaryLines.value
    return lines.length === 2 && lines[0].endsWith('…') ? [lines[1]] : lines
  }
  return summaryLines.value.slice(0, summaryPreviewCount)
})
watch(
  () => task.value?.id,
  () => {
    summaryExpanded.value = false
  },
)

const taskStatusLabel = computed(() => {
  switch (task.value?.status) {
    case 'completed':
      return '已完成'
    case 'partial':
      return '部分完成'
    case 'failed':
      return '失败'
    case 'running':
      return '生成中'
    default:
      return task.value?.status ?? ''
  }
})
const taskTagType = computed<'success' | 'warning' | 'danger' | 'info'>(() => {
  switch (task.value?.status) {
    case 'completed':
      return 'success'
    case 'partial':
      return 'warning'
    case 'failed':
      return 'danger'
    default:
      return 'info'
  }
})

function onProjectsLoaded(list: Project[]) {
  projects.value = list
  projectsLoaded.value = true
}

async function loadTools(preserveSelection = false) {
  if (!projectId.value) {
    tools.value = []
    selectedToolIds.value = []
    return
  }
  try {
    tools.value = await fetchAllTools(projectId.value)
    if (preserveSelection) {
      // 生成后刷新样本数时保留用户已选子集，只剔除已不存在的 Tool。
      const validIds = new Set(tools.value.map((t) => t.id))
      selectedToolIds.value = selectedToolIds.value.filter((id) => validIds.has(id))
    } else {
      // 切换项目默认全选，方便直接生成。
      selectedToolIds.value = tools.value.map((t) => t.id)
    }
  } catch (e) {
    error.value = e instanceof Error ? e.message : '加载 Tools 失败'
  }
}

watch(projectId, () => loadTools())

async function generate() {
  if (!projectId.value) return
  error.value = ''
  if (languages.value.length === 0) {
    error.value = '请至少选择一种语言'
    return
  }
  if (sampleTypes.value.length === 0) {
    error.value = '请至少选择一种样本类型'
    return
  }
  const needsTools = sampleTypes.value.some((t) => t !== 'negative')
  if (needsTools && selectedToolIds.value.length === 0) {
    error.value = '请至少选择一个 Tool（仅生成负样本时可不选）'
    return
  }
  generating.value = true
  try {
    task.value = await api.createGenerationTask(projectId.value, {
      tool_ids: selectedToolIds.value,
      languages: languages.value,
      sample_types: sampleTypes.value,
      target_count: targetCount.value,
      custom_templates: customTemplatesText.value
        .split('\n')
        .map((line) => line.trim())
        .filter(Boolean),
    })
    if (task.value.status === 'completed') {
      ElMessage.success(`生成完成：${task.value.success_count} 条样本已进入待审核`)
    } else if (task.value.status === 'partial') {
      ElMessage.warning(`部分完成：实际生成 ${task.value.success_count} 条，请查看任务说明`)
    } else {
      ElMessage.error('生成失败，请查看任务说明')
    }
    await loadTools(true)
  } catch (e) {
    error.value = e instanceof ApiError ? e.displayText() : '生成失败'
  } finally {
    generating.value = false
  }
}

function goSamples() {
  if (projectId.value) router.push({ path: '/samples', query: { projectId: projectId.value } })
}
function goReview() {
  if (projectId.value) router.push({ path: '/review', query: { projectId: projectId.value } })
}
</script>

<style scoped>
.toolbar {
  display: flex;
  justify-content: space-between;
  align-items: center;
  margin-bottom: 16px;
  flex-wrap: wrap;
  gap: 12px;
}
.page-title {
  margin: 0;
  font-size: 20px;
}
.block {
  margin-bottom: 16px;
}
.block-top {
  margin-top: 16px;
}
.hint {
  color: #909399;
  font-size: 12px;
  margin-left: 10px;
  line-height: 1.6;
}
.tool-picker {
  display: flex;
  gap: 10px;
  width: 100%;
  align-items: center;
}
.tool-select {
  flex: 1;
  min-width: 0;
}
.tool-count {
  color: #909399;
  font-size: 12px;
  line-height: 1.6;
  margin-top: 4px;
}
.task-tag {
  margin-left: 10px;
}
.actions {
  margin-top: 16px;
  display: flex;
  gap: 10px;
}
.summary-lines {
  line-height: 1.7;
  word-break: break-word;
}
</style>
