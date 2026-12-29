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

    <template v-else>
      <el-card shadow="never" class="block">
        <template #header>生成范围（模板与 AI 生成共用）</template>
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
                placeholder="可多选；仅生成负样本/拒绝样本时可不选"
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
            <div v-if="projectId && tools.length === 0" class="hint-block">
              该项目暂无 Tool，请先到 Tools 页新建或导入；负样本可不选 Tool 直接生成。
            </div>
          </el-form-item>
          <el-form-item label="语言比例">
            <div class="language-weights">
              <span v-for="lang in languageOptions" :key="lang.value" class="language-weight">
                <el-checkbox-group v-model="languages">
                  <el-checkbox :value="lang.value">{{ lang.label }}</el-checkbox>
                </el-checkbox-group>
                <el-input-number
                  v-model="languageWeights[lang.value]"
                  :min="0"
                  :max="100"
                  :disabled="!languages.includes(lang.value)"
                  controls-position="right"
                  class="weight-input"
                />
              </span>
              <span class="hint">按此比例生成，默认中文:英文:中英混合 = 4:4:2</span>
            </div>
          </el-form-item>
        </el-form>
      </el-card>

      <el-card shadow="never" class="block">
        <template #header>模板生成（无需 API Key）</template>
        <el-form label-width="120px">
          <el-form-item label="样本类型">
            <el-checkbox-group v-model="sampleTypes">
              <el-checkbox value="standard">标准命令</el-checkbox>
              <el-checkbox value="colloquial">口语表达</el-checkbox>
              <el-checkbox value="concise">简短命令</el-checkbox>
              <el-checkbox value="boundary">边界值</el-checkbox>
              <el-checkbox value="negative">负样本</el-checkbox>
            </el-checkbox-group>
            <div class="hint-block">
              负样本为无关请求/不支持功能类文本，内部保存为 user + assistant 文本回复；
              数据集导出时转换为 reject_request 调用（项目需有该 Tool）。
            </div>
          </el-form-item>
          <el-form-item label="目标数量">
            <el-radio-group v-model="targetMode" size="small">
              <el-radio-button value="perTool">按每个 Tool</el-radio-button>
              <el-radio-button value="total">按总数</el-radio-button>
            </el-radio-group>
            <el-input-number
              v-if="targetMode === 'perTool'"
              v-model="targetPerTool"
              :min="1"
              :max="maxTarget"
              class="target-input"
            />
            <el-input-number v-else v-model="targetCount" :min="1" :max="maxTarget" class="target-input" />
            <span v-if="targetMode === 'perTool'" class="hint">
              条 × 已选 {{ selectedToolIds.length }} 个 Tool = 共 {{ templateTotalTarget }} 条
              <span v-if="templateTotalTarget > maxTarget" class="hint-error">（超过单次上限 {{ maxTarget }}）</span>
            </span>
            <span v-else class="hint">模板与参数组合不足时如实报告实际生成数，不重复凑数。</span>
          </el-form-item>
          <el-form-item label="自定义模板">
            <el-input
              v-model="customTemplatesText"
              type="textarea"
              :rows="5"
              placeholder="每行一条，使用 {参数名} 占位符，例如：&#10;麻烦把 Wi-Fi {enabled} 一下&#10;请将亮度设置为 {level}"
            />
            <div class="hint-block">可用占位符：参数名、{tool_name}、{tool_description}、{category}。布尔参数会渲染为开启/关闭或 on/off。</div>
          </el-form-item>
          <el-form-item>
            <el-button type="primary" :loading="generating" :disabled="!projectId || aiRunning || templateTotalTarget > maxTarget" @click="generate">
              开始模板生成
            </el-button>
            <el-button :disabled="!projectId" @click="goSamples">查看样本</el-button>
            <el-button :disabled="!projectId" @click="goReview">去审核</el-button>
          </el-form-item>
        </el-form>
      </el-card>

      <el-card shadow="never" class="block">
        <template #header>
          <span>AI 生成（说法更自然多样）</span>
          <el-tag v-if="aiSettings?.configured" type="success" size="small" class="header-tag">
            已配置：{{ aiSettings.provider || aiSettings.model }}
          </el-tag>
          <el-tag v-else type="warning" size="small" class="header-tag">未配置 AI 服务</el-tag>
        </template>
        <el-alert
          v-if="aiSettings && !aiSettings.configured"
          type="warning"
          show-icon
          :closable="false"
          class="block"
          title="尚未配置 AI 服务：请先到「设置」页填写 Base URL 与模型名（DeepSeek 官方接口或 cc-switch 本地代理均可），测试连接成功后再生成。"
        />
        <el-form label-width="120px">
          <el-form-item label="样本类型">
            <el-checkbox-group v-model="aiSampleTypes">
              <el-checkbox value="standard">标准命令</el-checkbox>
              <el-checkbox value="colloquial">口语表达</el-checkbox>
              <el-checkbox value="concise">简短命令</el-checkbox>
              <el-checkbox value="boundary">边界值</el-checkbox>
              <el-checkbox value="confusing">易混淆意图</el-checkbox>
              <el-checkbox value="clarification" :disabled="!hasClarifyTool">缺参数（澄清）</el-checkbox>
              <el-checkbox value="rejection" :disabled="!hasRejectTool">不支持请求（拒绝）</el-checkbox>
            </el-checkbox-group>
            <div class="hint-block">
              系统先定目标 Tool 与参数值，AI 只写用户说法，标签不会被 AI 改动。
              <span v-if="!hasRejectTool">项目中没有 reject_request Tool，拒绝类型不可用；</span>
              <span v-if="!hasClarifyTool">项目中没有 request_clarification Tool，澄清类型不可用；</span>
              易混淆意图会挑名称/类别相近的 Tool 对，要求说法带区分信息。
            </div>
          </el-form-item>
          <el-form-item label="目标数量">
            <el-radio-group v-model="aiTargetMode" size="small">
              <el-radio-button value="perTool">按每个 Tool</el-radio-button>
              <el-radio-button value="total">按总数</el-radio-button>
            </el-radio-group>
            <el-input-number
              v-if="aiTargetMode === 'perTool'"
              v-model="aiTargetPerTool"
              :min="1"
              :max="maxTarget"
              class="target-input"
            />
            <el-input-number v-else v-model="aiTargetCount" :min="1" :max="maxTarget" class="target-input" />
            <span v-if="aiTargetMode === 'perTool'" class="hint">
              条 × 已选 {{ selectedToolIds.length }} 个 Tool = 共 {{ aiTotalTarget }} 条
              <span v-if="aiTotalTarget > maxTarget" class="hint-error">（超过单次上限 {{ maxTarget }}）</span>
            </span>
            <span v-else class="hint">按批调用 AI 接口，会消耗额度；失败/重复会如实报告，已成功样本保留。</span>
          </el-form-item>
          <el-form-item>
            <el-button
              type="primary"
              :loading="aiRunning"
              :disabled="!projectId || !aiSettings?.configured || aiTotalTarget > maxTarget"
              @click="generateAI"
            >
              {{ aiRunning ? 'AI 生成中…' : '开始 AI 生成' }}
            </el-button>
            <el-button @click="$router.push('/settings')">去设置 AI 服务</el-button>
          </el-form-item>
        </el-form>
      </el-card>
    </template>

    <el-card v-if="task" shadow="never" class="block">
      <template #header>
        <span>生成任务 #{{ task.id }}（{{ task.config.source === 'ai' ? 'AI 生成' : '模板生成' }}）</span>
        <el-tag :type="taskTagType" class="task-tag">{{ taskStatusLabel }}</el-tag>
      </template>
      <el-progress
        v-if="task.status === 'running'"
        :percentage="taskProgress"
        :stroke-width="14"
        class="block"
      />
      <el-descriptions :column="4" border>
        <el-descriptions-item label="目标数量">{{ task.requested_count }}<span v-if="task.config.target_per_tool">（每 Tool {{ task.config.target_per_tool }} 条）</span></el-descriptions-item>
        <el-descriptions-item label="成功生成">{{ task.success_count }}</el-descriptions-item>
        <el-descriptions-item label="跳过重复">{{ task.skipped_count }}</el-descriptions-item>
        <el-descriptions-item label="失败">{{ task.failed_count }}</el-descriptions-item>
        <el-descriptions-item v-if="task.config.source !== 'ai'" label="候选容量">{{ task.config.capacity ?? '—' }}</el-descriptions-item>
        <el-descriptions-item label="开始时间">{{ task.started_at ? formatTime(task.started_at) : '—' }}</el-descriptions-item>
        <el-descriptions-item label="完成时间">{{ task.finished_at ? formatTime(task.finished_at) : '—' }}</el-descriptions-item>
      </el-descriptions>
      <div v-if="task.config.source === 'ai'" class="batch-line">{{ batchLine }}</div>
      <div v-if="task.recent_samples?.length" class="recent-samples">
        <div class="recent-title">最近生成的说法</div>
        <div v-for="(sample, i) in task.recent_samples" :key="i" class="recent-item">
          <span class="recent-text">{{ sample.user_text }}</span>
          <el-tag size="small" type="info">{{ sample.tool_name }}</el-tag>
        </div>
      </div>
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
        <el-button
          v-if="task.config.source === 'ai' && task.status === 'running'"
          type="danger"
          plain
          :loading="cancelling"
          @click="cancelAI"
        >
          停止生成
        </el-button>
        <el-button type="primary" @click="goReview">去审核生成的样本</el-button>
        <el-button @click="goSamples">在样本管理中查看</el-button>
        <el-button
          v-if="task.config.source === 'ai' && task.status !== 'running' && task.status !== 'completed'"
          :loading="aiRunning"
          @click="retryAI"
        >
          按原配置重试
        </el-button>
      </div>
    </el-card>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { ElMessage, ElMessageBox } from 'element-plus'
import {
  api,
  ApiError,
  fetchAllTools,
  formatTime,
  type AISettings,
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
const languageOptions = [
  { value: 'zh', label: '中文' },
  { value: 'en', label: '英文' },
  { value: 'mixed', label: '中英混合' },
]
const languageWeights = ref<Record<string, number>>({ zh: 4, en: 4, mixed: 2 })
const sampleTypes = ref<string[]>(['standard'])
// 目标数量模式：默认按每个 Tool（每 Tool 10 条），记住上次选择。
type TargetMode = 'perTool' | 'total'
function loadTargetMode(key: string): TargetMode {
  try {
    return localStorage.getItem(key) === 'total' ? 'total' : 'perTool'
  } catch {
    return 'perTool'
  }
}
function saveTargetMode(key: string, mode: TargetMode) {
  try {
    localStorage.setItem(key, mode)
  } catch {
    // 隐私模式等场景下忽略，页面状态仍有效。
  }
}
// 单次生成上限来自后端 config.yaml 的 generation.max_target，接口失败回退 20000。
const maxTarget = ref(20000)
const targetMode = ref<TargetMode>(loadTargetMode('generationTargetMode'))
const targetPerTool = ref(10)
const targetCount = ref(50)
watch(targetMode, (mode) => saveTargetMode('generationTargetMode', mode))
const templateTotalTarget = computed(() =>
  targetMode.value === 'perTool'
    ? targetPerTool.value * selectedToolIds.value.length
    : targetCount.value,
)
const customTemplatesText = ref('')
const generating = ref(false)
const error = ref('')
const task = ref<GenerationTask | null>(null)

const aiSettings = ref<AISettings | null>(null)
const aiSampleTypes = ref<string[]>(['standard', 'colloquial'])
const aiTargetMode = ref<TargetMode>(loadTargetMode('aiGenerationTargetMode'))
const aiTargetPerTool = ref(10)
const aiTargetCount = ref(100)
watch(aiTargetMode, (mode) => saveTargetMode('aiGenerationTargetMode', mode))
const aiTotalTarget = computed(() =>
  aiTargetMode.value === 'perTool'
    ? aiTargetPerTool.value * selectedToolIds.value.length
    : aiTargetCount.value,
)
const aiRunning = ref(false)
const cancelling = ref(false)
let pollTimer: ReturnType<typeof setInterval> | null = null

const hasRejectTool = computed(() => tools.value.some((t) => t.name === 'reject_request'))
const hasClarifyTool = computed(() => tools.value.some((t) => t.name === 'request_clarification'))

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
    case 'cancelled':
      return '已停止'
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
    case 'cancelled':
      return 'warning'
    case 'failed':
      return 'danger'
    default:
      return 'info'
  }
})
// 秒表：生成中每秒刷新「已等待」时长，让用户看到 AI 是否在回复。
const nowMs = ref(Date.now())
let tickTimer: ReturnType<typeof setInterval> | null = null
function startTicking() {
  if (tickTimer) return
  tickTimer = setInterval(() => {
    nowMs.value = Date.now()
  }, 1000)
}
function stopTicking() {
  if (tickTimer) {
    clearInterval(tickTimer)
    tickTimer = null
  }
}

const batchLine = computed(() => {
  const t = task.value
  if (!t) return ''
  const parts: string[] = []
  if (t.last_batch_at) {
    const dur = Math.max(1, Math.round(t.last_batch_duration_ms / 1000))
    parts.push(
      `最近一批完成于 ${formatTime(t.last_batch_at)}，耗时 ${dur}s，成功 ${t.last_batch_success} 条`,
    )
  }
  if (t.status === 'running') {
    const since = t.last_batch_at ?? t.started_at
    const waited = since ? Math.max(0, Math.floor((nowMs.value - new Date(since).getTime()) / 1000)) : 0
    parts.push(
      t.last_batch_at
        ? `正在等待下一批 AI 返回…（已等 ${waited}s）`
        : `正在等待第一批 AI 返回…（已等 ${waited}s）`,
    )
  }
  return parts.join('；')
})

const taskProgress = computed(() => {
  if (!task.value || task.value.requested_count === 0) return 0
  const done = task.value.success_count + task.value.failed_count + task.value.skipped_count
  return Math.min(100, Math.round((done / task.value.requested_count) * 100))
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
    // control Tool 缺失时剔除不可用的 AI 类型，避免提交后才报错。
    aiSampleTypes.value = aiSampleTypes.value.filter((t) => {
      if (t === 'rejection') return hasRejectTool.value
      if (t === 'clarification') return hasClarifyTool.value
      return true
    })
  } catch (e) {
    error.value = e instanceof Error ? e.message : '加载 Tools 失败'
  }
}

watch(projectId, () => {
  loadTools()
  restoreLatestTask()
})

// 进入生成页/切换项目时恢复显示最近任务：生成在后端独立运行，
// 切走页面不会中断，回来继续轮询；已结束的显示终态。
async function restoreLatestTask() {
  const pid = projectId.value
  stopPolling()
  task.value = null
  aiRunning.value = false
  if (!pid) return
  try {
    const latest = await api.getLatestGenerationTask(pid)
    if (projectId.value !== pid || !latest) return
    task.value = latest
    if (latest.status === 'running') {
      aiRunning.value = latest.config.source === 'ai'
      startPolling(latest.id)
    }
  } catch {
    // 恢复失败不影响新建生成。
  }
}

async function loadGenerationLimits() {
  try {
    const limits = await api.getGenerationLimits()
    if (limits.max_target > 0) maxTarget.value = limits.max_target
  } catch {
    // 保持默认 20000，后端校验仍以配置为准。
  }
}

async function loadAISettings() {
  try {
    aiSettings.value = await api.getAISettings()
  } catch {
    aiSettings.value = null
  }
}

function reportTaskResult() {
  if (!task.value) return
  if (task.value.status === 'completed') {
    ElMessage.success(`生成完成：${task.value.success_count} 条样本已进入待审核`)
  } else if (task.value.status === 'partial') {
    ElMessage.warning(`部分完成：实际生成 ${task.value.success_count} 条，请查看任务说明`)
  } else if (task.value.status === 'failed') {
    ElMessage.error('生成失败，请查看任务说明')
  } else if (task.value.status === 'cancelled') {
    ElMessage.warning(`生成已停止，已保留 ${task.value.success_count} 条样本`)
  }
}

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
      language_weights: languageWeights.value,
      sample_types: sampleTypes.value,
      target_count: targetMode.value === 'total' ? targetCount.value : 0,
      target_per_tool: targetMode.value === 'perTool' ? targetPerTool.value : 0,
      custom_templates: customTemplatesText.value
        .split('\n')
        .map((line) => line.trim())
        .filter(Boolean),
    })
    reportTaskResult()
    await loadTools(true)
  } catch (e) {
    error.value = e instanceof ApiError ? e.displayText() : '生成失败'
  } finally {
    generating.value = false
  }
}

function stopPolling() {
  if (pollTimer) {
    clearInterval(pollTimer)
    pollTimer = null
  }
  stopTicking()
}

function startPolling(taskId: number) {
  stopPolling()
  startTicking()
  pollTimer = setInterval(async () => {
    try {
      task.value = await api.getGenerationTask(taskId)
      if (task.value.status !== 'running') {
        stopPolling()
        aiRunning.value = false
        reportTaskResult()
        await loadTools(true)
      }
    } catch {
      // 轮询失败不打断生成，下个周期再试。
    }
  }, 2000)
}

async function generateAI() {
  if (!projectId.value) return
  error.value = ''
  if (languages.value.length === 0) {
    error.value = '请至少选择一种语言'
    return
  }
  if (aiSampleTypes.value.length === 0) {
    error.value = '请至少选择一种 AI 样本类型'
    return
  }
  const needsTools = aiSampleTypes.value.some((t) => t !== 'rejection')
  if (needsTools && selectedToolIds.value.length === 0) {
    error.value = '请至少选择一个 Tool（仅生成不支持请求/拒绝样本时可不选）'
    return
  }
  aiRunning.value = true
  try {
    task.value = await api.createAIGenerationTask(projectId.value, {
      tool_ids: selectedToolIds.value,
      languages: languages.value,
      language_weights: languageWeights.value,
      sample_types: aiSampleTypes.value,
      target_count: aiTargetMode.value === 'total' ? aiTargetCount.value : 0,
      target_per_tool: aiTargetMode.value === 'perTool' ? aiTargetPerTool.value : 0,
    })
    if (task.value.status === 'running') {
      startPolling(task.value.id)
    } else {
      aiRunning.value = false
      reportTaskResult()
    }
  } catch (e) {
    aiRunning.value = false
    error.value = e instanceof ApiError ? e.displayText() : 'AI 生成失败'
  }
}

async function cancelAI() {
  if (!task.value || task.value.status !== 'running') return
  try {
    await ElMessageBox.confirm(
      '停止后不再生成新样本，正在请求的这一批会中断，已生成的样本会保留。确定停止吗？',
      '停止生成',
      { type: 'warning', confirmButtonText: '停止生成', cancelButtonText: '继续生成' },
    )
  } catch {
    return
  }
  cancelling.value = true
  try {
    task.value = await api.cancelGenerationTask(task.value.project_id, task.value.id)
    if (task.value.status === 'running') {
      // 后端收尾中，继续轮询到终态（已停止）后按钮自动消失。
      ElMessage.info('已发送停止请求，正在收尾…')
      startPolling(task.value.id)
    } else {
      aiRunning.value = false
      reportTaskResult()
      await loadTools(true)
    }
  } catch (e) {
    error.value = e instanceof ApiError ? e.displayText() : '停止生成失败'
  } finally {
    cancelling.value = false
  }
}

async function retryAI() {
  if (!task.value) return
  error.value = ''
  aiRunning.value = true
  try {
    task.value = await api.retryGenerationTask(task.value.id)
    if (task.value.status === 'running') {
      startPolling(task.value.id)
    } else {
      aiRunning.value = false
      reportTaskResult()
    }
  } catch (e) {
    aiRunning.value = false
    error.value = e instanceof ApiError ? e.displayText() : '重试失败'
  }
}

function goSamples() {
  if (projectId.value) router.push({ path: '/samples', query: { projectId: projectId.value } })
}
function goReview() {
  if (projectId.value) router.push({ path: '/review', query: { projectId: projectId.value } })
}

onMounted(() => {
  loadAISettings()
  loadGenerationLimits()
})
onBeforeUnmount(stopPolling)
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
.hint-block {
  color: #909399;
  font-size: 12px;
  line-height: 1.7;
  margin-top: 4px;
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
.language-weights {
  display: flex;
  align-items: center;
  gap: 18px;
  flex-wrap: wrap;
}
.language-weight {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}
.weight-input {
  width: 86px;
}
.target-input {
  margin-left: 10px;
}
.hint-error {
  color: #f56c6c;
}
.tool-count {
  color: #909399;
  font-size: 12px;
  line-height: 1.6;
  margin-top: 4px;
}
.header-tag {
  margin-left: 10px;
}
.task-tag {
  margin-left: 10px;
}
.actions {
  margin-top: 16px;
  display: flex;
  gap: 10px;
}
.batch-line {
  margin-top: 12px;
  color: #606266;
  font-size: 13px;
  line-height: 1.7;
}
.recent-samples {
  margin-top: 10px;
}
.recent-title {
  color: #909399;
  font-size: 12px;
  margin-bottom: 6px;
}
.recent-item {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 12px;
  padding: 4px 0;
  border-bottom: 1px solid #f0f0f0;
  font-size: 13px;
}
.recent-text {
  word-break: break-word;
}
.summary-lines {
  line-height: 1.7;
  word-break: break-word;
}
</style>
