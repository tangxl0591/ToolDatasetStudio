// 与后端 /api/v1 对接的类型与请求封装。
// 后端统一响应：{ data, error }，出错时 error 含 code / message / details。

export interface FieldError {
  path: string
  message: string
}

export class ApiError extends Error {
  code: string
  details: FieldError[]
  constructor(code: string, message: string, details: FieldError[] = []) {
    super(message)
    this.code = code
    this.details = details
  }
  /** 拼成适合直接展示的中文文本（含字段级细节）。 */
  displayText(): string {
    if (this.details.length <= 1) return this.message
    return this.details.map((d) => `${d.path}：${d.message}`).join('；')
  }
}

interface Envelope<T> {
  data: T
  error: { code: string; message: string; details?: FieldError[] } | null
}

async function request<T>(method: string, url: string, body?: unknown): Promise<T> {
  let resp: Response
  try {
    resp = await fetch(url, {
      method,
      headers: body === undefined ? undefined : { 'Content-Type': 'application/json' },
      body: body === undefined ? undefined : JSON.stringify(body),
    })
  } catch {
    throw new ApiError('NETWORK_ERROR', '无法连接本地服务，请确认 ToolDatasetStudio 正在运行')
  }
  let payload: Envelope<T> | null = null
  try {
    payload = (await resp.json()) as Envelope<T>
  } catch {
    // 非 JSON 响应（如代理错误页）
  }
  if (!resp.ok || !payload || payload.error) {
    const e = payload?.error
    throw new ApiError(e?.code ?? 'HTTP_' + resp.status, e?.message ?? `请求失败（HTTP ${resp.status}）`, e?.details ?? [])
  }
  return payload.data
}

export interface ListData<T> {
  items: T[]
  total: number
  page: number
  page_size: number
}

export interface Project {
  id: number
  name: string
  description: string
  tool_count: number
  sample_count: number
  pending_review_count: number
  created_at: string
  updated_at: string
}

export interface Tool {
  id: number
  project_id: number
  name: string
  category: string
  description: string
  parameters: Record<string, unknown>
  sample_count: number
  created_at: string
  updated_at: string
}

export interface ToolInput {
  name: string
  category: string
  description: string
  parameters: Record<string, unknown>
}

export interface ImportResult {
  total: number
  success_count: number
  failed_count: number
  results: { index: number; name?: string; success: boolean; error?: string }[]
}

export interface StatsOverview {
  project_count: number
  tool_count: number
  sample_count: number
  sample_status_counts: Record<string, number>
  pending_review_count: number
  approved_count: number
  rejected_count: number
  validation_failed_count: number
  conflict_count: number
}

export interface SampleValidation {
  valid: boolean
  errors: FieldError[]
  warnings?: string[]
  conflict: boolean
  near_duplicate: boolean
  checked_at: string
}

export interface Sample {
  id: number
  project_id: number
  tool_id: number | null
  tool_name: string
  user_text: string
  arguments: Record<string, unknown>
  assistant_text: string
  messages: unknown[]
  language: string
  sample_type: string
  source: string
  status: string
  validation: SampleValidation
  normalized_hash: string
  is_conflict: boolean
  is_near_duplicate: boolean
  generation_task_id: number | null
  created_at: string
  updated_at: string
}

export interface SampleInput {
  tool_id?: number | null
  tool_name?: string
  user_text: string
  arguments: Record<string, unknown>
  assistant_text?: string
  language: string
  sample_type: string
}

export interface SampleFilters {
  tool_id?: number | string
  status?: string
  language?: string
  source?: string
  sample_type?: string
  keyword?: string
  conflict?: boolean
}

export interface GenerationTask {
  id: number
  project_id: number
  status: string
  config: {
    source?: string
    tool_ids?: number[]
    languages?: string[]
    language_weights?: Record<string, number>
    sample_types?: string[]
    target_count?: number
    target_per_tool?: number
    custom_templates?: string[]
    capacity?: number
    template_errors?: string[] | null
  }
  requested_count: number
  success_count: number
  failed_count: number
  skipped_count: number
  error_summary: string
  last_batch_at: string | null
  last_batch_duration_ms: number
  last_batch_success: number
  recent_samples: { user_text: string; tool_name: string; created_at: string }[]
  started_at: string | null
  finished_at: string | null
  created_at: string
  updated_at: string
}

export interface GenerationInput {
  tool_ids: number[]
  languages: string[]
  language_weights: Record<string, number>
  sample_types: string[]
  target_count: number
  /** >0 时按每 Tool 条数换算总目标，优先于 target_count。 */
  target_per_tool: number
  custom_templates: string[]
}

export interface AIGenerationInput {
  tool_ids: number[]
  languages: string[]
  language_weights: Record<string, number>
  sample_types: string[]
  target_count: number
  /** >0 时按每 Tool 条数换算总目标，优先于 target_count。 */
  target_per_tool: number
}

export interface AISettings {
  provider: string
  base_url: string
  model: string
  api_key_masked: string
  has_api_key: boolean
  timeout_seconds: number
  concurrency: number
  configured: boolean
}

export interface AISettingsInput {
  provider: string
  base_url: string
  model: string
  /** 留空表示不修改已保存的 Key；clear_api_key 为 true 时清除。 */
  api_key: string
  clear_api_key?: boolean
  timeout_seconds: number
  concurrency: number
}

export interface AITestResult {
  success: boolean
  message: string
  reply?: string
  model?: string
  latency_ms?: number
}

export interface AICapabilityBatch {
  language: string
  language_label: string
  duration_ms: number
  request_ok: boolean
  parse_ok: boolean
  expected: number
  returned: number
  language_pass: number
  language_rate: number
  error?: string
}

export interface AICapabilityReport {
  model: string
  batches: AICapabilityBatch[]
  avg_batch_ms: number
  max_batch_ms: number
  parse_success_rate: number
  language_rate: number
  examples: { language: string; sample_type: string; text: string }[]
  verdict: string
  recommended_concurrency: number
  concurrency_label: string
  recommended_timeout_seconds: number
  notes: string[]
}

export interface BatchReviewResult {
  action: string
  total: number
  success_count: number
  failed_count: number
  results: { id: number; success: boolean; status?: string; error?: string }[]
}

export interface BatchReviewAllResult {
  action: string
  total: number
  success_count: number
  skipped_count: number
  failed_count: number
  skipped_reasons: { conflict: number; validation_failed: number }
}

export interface BatchDeleteResult {
  total: number
  success_count: number
  failed_count: number
  results: { id: number; success: boolean; error?: string }[]
}

export type ExportFormat = 'openai' | 'functiongemma'

export interface ExcludedCounts {
  not_approved: number
  conflict: number
  validation_failed: number
  negative_without_reject_tool: number
}

export interface ExportPreview {
  format: ExportFormat
  total_samples: number
  exportable_count: number
  excluded_count: number
  excluded: ExcludedCounts
  tool_distribution: Record<string, number>
  language_distribution: Record<string, number>
  has_reject_tool: boolean
}

export interface ExportInput {
  format: ExportFormat
  ratios: { train: number; validation: number; test: number }
  seed: number
  tool_scope: 'all' | 'relevant' | 'hard'
}

export interface ExportManifest {
  files: { name: string; size?: number }[]
  counts: { train: number; validation: number; test: number }
  total_exported: number
  excluded_count: number
  excluded: ExcludedCounts
  tool_distribution: Record<string, number>
  language_distribution: Record<string, number>
  warnings: string[]
}

export interface ExportRecord {
  id: number
  project_id: number
  version: string
  format: ExportFormat
  split_config: {
    format: ExportFormat
    ratios: { train: number; validation: number; test: number }
    seed: number
    tool_scope: 'all' | 'relevant' | 'hard'
  }
  manifest: ExportManifest
  output_path: string
  created_at: string
}

function qs(params: Record<string, string | number | undefined>): string {
  const sp = new URLSearchParams()
  for (const [k, v] of Object.entries(params)) {
    if (v !== undefined && v !== '') sp.set(k, String(v))
  }
  const s = sp.toString()
  return s ? `?${s}` : ''
}

export const api = {
  statsOverview: () => request<StatsOverview>('GET', '/api/v1/stats/overview'),

  listProjects: (page: number, pageSize: number, q = '') =>
    request<ListData<Project>>('GET', `/api/v1/projects${qs({ page, page_size: pageSize, q })}`),
  createProject: (name: string, description: string) =>
    request<Project>('POST', '/api/v1/projects', { name, description }),
  updateProject: (id: number, name: string, description: string) =>
    request<Project>('PUT', `/api/v1/projects/${id}`, { name, description }),
  deleteProject: (id: number) => request<{ id: number; deleted: boolean }>('DELETE', `/api/v1/projects/${id}`),

  listTools: (projectId: number, page: number, pageSize: number, q = '', category = '') =>
    request<ListData<Tool>>(
      'GET',
      `/api/v1/projects/${projectId}/tools${qs({ page, page_size: pageSize, q, category })}`,
    ),
  createTool: (projectId: number, input: ToolInput) =>
    request<Tool>('POST', `/api/v1/projects/${projectId}/tools`, input),
  updateTool: (id: number, input: ToolInput) => request<Tool>('PUT', `/api/v1/tools/${id}`, input),
  deleteTool: (id: number, force = false) =>
    request<{ id: number; deleted: boolean; deleted_sample_count: number }>('DELETE', `/api/v1/tools/${id}${force ? '?force=1' : ''}`),

  /** 导入 Tools JSON 文本（数组或 {"tools":[...]}），逐条校验并返回明细。 */
  importTools: async (projectId: number, jsonText: string): Promise<ImportResult> => {
    let resp: Response
    try {
      resp = await fetch(`/api/v1/projects/${projectId}/tools/import`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: jsonText,
      })
    } catch {
      throw new ApiError('NETWORK_ERROR', '无法连接本地服务，请确认 ToolDatasetStudio 正在运行')
    }
    const payload = (await resp.json().catch(() => null)) as Envelope<ImportResult> | null
    if (!resp.ok || !payload || payload.error) {
      const e = payload?.error
      throw new ApiError(e?.code ?? 'HTTP_' + resp.status, e?.message ?? `导入失败（HTTP ${resp.status}）`, e?.details ?? [])
    }
    return payload.data
  },

  /** 导出项目全部 Tools。openai=参数类型小写，functiongemma=大写。 */
  exportTools: (projectId: number, format: ExportFormat = 'openai') =>
    request<unknown[]>('GET', `/api/v1/projects/${projectId}/tools/export?format=${format}`),

  createGenerationTask: (projectId: number, input: GenerationInput) =>
    request<GenerationTask>('POST', `/api/v1/projects/${projectId}/generation-tasks`, input),
  createAIGenerationTask: (projectId: number, input: AIGenerationInput) =>
    request<GenerationTask>('POST', `/api/v1/projects/${projectId}/ai-generation-tasks`, input),
  getGenerationTask: (id: number) => request<GenerationTask>('GET', `/api/v1/generation-tasks/${id}`),
  /** 项目最近一个生成任务（无任务时为 null），进生成页恢复显示用。 */
  getLatestGenerationTask: (projectId: number) =>
    request<GenerationTask | null>('GET', `/api/v1/projects/${projectId}/generation-tasks/latest`),
  retryGenerationTask: (id: number) =>
    request<GenerationTask>('POST', `/api/v1/generation-tasks/${id}/retry`),
  /** 停止运行中的 AI 生成：已生成样本保留，任务终态 cancelled。 */
  cancelGenerationTask: (projectId: number, taskId: number) =>
    request<GenerationTask>('POST', `/api/v1/projects/${projectId}/generation-tasks/${taskId}/cancel`),

  getGenerationLimits: () =>
    request<{ max_target: number }>('GET', '/api/v1/generation-limits'),
  getAISettings: () => request<AISettings>('GET', '/api/v1/settings/ai'),
  updateAISettings: (input: AISettingsInput) =>
    request<AISettings>('PUT', '/api/v1/settings/ai', input),
  testAISettings: (input: AISettingsInput) =>
    request<AITestResult>('POST', '/api/v1/settings/ai/test', input),
  /** 模型能力测试：串行 3 批探针，慢模型可能 1–3 分钟，同步等待返回。 */
  capabilityTestAISettings: (input: AISettingsInput) =>
    request<AICapabilityReport>('POST', '/api/v1/settings/ai/capability-test', input),

  listSamples: (projectId: number, page: number, pageSize: number, filters: SampleFilters = {}) =>
    request<ListData<Sample>>(
      'GET',
      `/api/v1/projects/${projectId}/samples${qs({
        page,
        page_size: pageSize,
        tool_id: filters.tool_id,
        status: filters.status,
        language: filters.language,
        source: filters.source,
        sample_type: filters.sample_type,
        keyword: filters.keyword,
        conflict: filters.conflict ? 1 : undefined,
      })}`,
    ),
  createSample: (projectId: number, input: SampleInput) =>
    request<Sample>('POST', `/api/v1/projects/${projectId}/samples`, input),
  updateSample: (id: number, input: SampleInput) => request<Sample>('PUT', `/api/v1/samples/${id}`, input),
  deleteSample: (id: number) => request<{ id: number; deleted: boolean }>('DELETE', `/api/v1/samples/${id}`),
  validateSample: (id: number) => request<Sample>('POST', `/api/v1/samples/${id}/validate`),
  batchReview: (projectId: number, ids: number[], action: 'approve' | 'reject' | 'revalidate') =>
    request<BatchReviewResult>('POST', `/api/v1/projects/${projectId}/samples/batch-review`, { ids, action }),
  /** 全部通过/全部拒绝：作用于当前筛选命中的全部样本（不限分页）。 */
  batchReviewAll: (projectId: number, action: 'approve' | 'reject', filters: SampleFilters) =>
    request<BatchReviewAllResult>('POST', `/api/v1/projects/${projectId}/samples/batch-review-all`, {
      action,
      filters,
    }),
  batchDeleteSamples: (projectId: number, ids: number[]) =>
    request<BatchDeleteResult>('POST', `/api/v1/projects/${projectId}/samples/batch-delete`, { ids }),

  previewExport: (projectId: number, format: ExportFormat) =>
    request<ExportPreview>('GET', `/api/v1/projects/${projectId}/exports/preview?format=${format}`),
  createExport: (projectId: number, input: ExportInput) =>
    request<ExportRecord>('POST', `/api/v1/projects/${projectId}/exports`, input),
  listExports: (projectId: number, page: number, pageSize: number) =>
    request<ListData<ExportRecord>>(
      'GET',
      `/api/v1/projects/${projectId}/exports${qs({ page, page_size: pageSize })}`,
    ),
  /** 导出包 zip 下载地址（浏览器直接下载）。 */
  exportDownloadUrl: (exportId: number) => `/api/v1/exports/${exportId}/download`,
}

/** 拉取项目全部 Tools（自动翻页），供分组展示。 */
export async function fetchAllTools(projectId: number): Promise<Tool[]> {
  const pageSize = 100
  const first = await api.listTools(projectId, 1, pageSize)
  const items = [...first.items]
  const pages = Math.ceil(first.total / pageSize)
  for (let p = 2; p <= pages; p++) {
    const next = await api.listTools(projectId, p, pageSize)
    items.push(...next.items)
  }
  return items
}

/** 格式化后端时间字符串为本地可读形式。 */
export function formatTime(iso: string): string {
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return iso
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`
}

export const languageLabels: Record<string, string> = {
  zh: '中文',
  en: '英文',
  mixed: '中英混合',
}

export const sampleTypeLabels: Record<string, string> = {
  standard: '标准命令',
  colloquial: '口语表达',
  concise: '简短命令',
  boundary: '边界值',
  confusing: '易混淆意图',
  invalid: '缺参数/无效输入',
  clarification: '缺参数（澄清）',
  rejection: '不支持请求（拒绝）',
  negative: '负样本',
}

export const sourceLabels: Record<string, string> = {
  template: '模板生成',
  manual: '手动新建',
  ai: 'AI 生成',
  import: '导入',
}

export const statusLabels: Record<string, string> = {
  draft: '草稿',
  validated: '已校验',
  pending_review: '待审核',
  approved: '已通过',
  rejected: '已拒绝',
}

export function statusTagType(status: string): 'success' | 'warning' | 'danger' | 'info' | 'primary' {
  switch (status) {
    case 'approved':
      return 'success'
    case 'pending_review':
      return 'warning'
    case 'rejected':
      return 'danger'
    case 'validated':
      return 'primary'
    default:
      return 'info'
  }
}
