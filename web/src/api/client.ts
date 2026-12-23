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
  deleteTool: (id: number) => request<{ id: number; deleted: boolean }>('DELETE', `/api/v1/tools/${id}`),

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

  /** 导出项目全部 Tools 为 OpenAI 风格 JSON 数组。 */
  exportTools: (projectId: number) =>
    request<unknown[]>('GET', `/api/v1/projects/${projectId}/tools/export`),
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
