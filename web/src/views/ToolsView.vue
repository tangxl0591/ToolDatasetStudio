<template>
  <div>
    <div class="toolbar">
      <h2 class="page-title">Tools</h2>
      <div class="toolbar-right">
        <el-select
          v-model="selectedProjectId"
          placeholder="选择项目"
          style="width: 260px"
          :disabled="projects.length === 0"
          @change="onProjectChange"
        >
          <el-option v-for="p in projects" :key="p.id" :label="p.name" :value="p.id" />
        </el-select>
        <el-input v-model="keyword" placeholder="搜索名称或描述" clearable style="width: 220px" />
        <el-select v-model="categoryFilter" placeholder="全部类别" clearable style="width: 150px">
          <el-option v-for="c in categories" :key="c" :label="c" :value="c" />
        </el-select>
        <el-button :disabled="!selectedProjectId" @click="importVisible = true">导入 JSON</el-button>
        <el-dropdown :disabled="!selectedProjectId" @command="exportJson">
          <el-button :disabled="!selectedProjectId">
            导出 JSON<el-icon class="el-icon--right"><ArrowDown /></el-icon>
          </el-button>
          <template #dropdown>
            <el-dropdown-menu>
              <el-dropdown-item command="openai">导出 OpenAI 格式（类型小写）</el-dropdown-item>
              <el-dropdown-item command="functiongemma">
                导出 FunctionGemma 格式（类型大写）
              </el-dropdown-item>
            </el-dropdown-menu>
          </template>
        </el-dropdown>
        <el-button type="primary" :disabled="!selectedProjectId" @click="openCreate">新建 Tool</el-button>
      </div>
    </div>

    <el-alert v-if="error" type="error" :title="error" show-icon :closable="false" class="block" />

    <el-empty v-if="!loading && projects.length === 0" description="还没有项目">
      <el-button type="primary" @click="$router.push('/projects')">去创建项目</el-button>
    </el-empty>

    <div v-else v-loading="loading">
      <el-empty
        v-if="!loading && filteredTools.length === 0"
        :description="tools.length === 0 ? '该项目暂无 Tool，点击「新建 Tool」或「导入 JSON」添加' : '没有符合筛选条件的 Tool'"
      />
      <el-collapse v-if="groupedTools.length" v-model="expandedCategories" class="tools-collapse">
        <el-collapse-item
          v-for="group in groupedTools"
          :key="group.category"
          :name="group.category"
          class="tool-group"
        >
          <template #title>
            <span class="group-title">{{ group.category }}</span>
            <span class="group-count">{{ group.items.length }} 个</span>
          </template>
          <!-- 仅展开的类别挂载表格，避免 84 个 Tool 时一次渲染全部行拖慢虚拟机浏览器。 -->
          <el-table v-if="expandedCategories.includes(group.category)" :data="group.items">
            <el-table-column prop="name" label="名称" min-width="200">
              <template #default="{ row }">
                <code class="tool-name">{{ row.name }}</code>
              </template>
            </el-table-column>
            <el-table-column label="描述" min-width="320">
              <template #default="{ row }">
                <span class="description-text" :title="row.description">{{ row.description }}</span>
              </template>
            </el-table-column>
            <el-table-column label="参数" min-width="200">
              <template #default="{ row }">{{ paramSummary(row) }}</template>
            </el-table-column>
            <el-table-column prop="sample_count" label="样本数" width="90" />
            <el-table-column label="更新时间" width="170">
              <template #default="{ row }">{{ formatTime(row.updated_at) }}</template>
            </el-table-column>
            <el-table-column label="操作" width="130" fixed="right">
              <template #default="{ row }">
                <el-button link type="primary" @click="openEdit(row)">编辑</el-button>
                <el-button link type="danger" @click="confirmDelete(row)">删除</el-button>
              </template>
            </el-table-column>
          </el-table>
        </el-collapse-item>
      </el-collapse>
    </div>

    <ToolEditorDialog
      v-if="selectedProjectId"
      v-model:visible="editorVisible"
      :project-id="selectedProjectId"
      :tool="editingTool"
      :categories="categories"
      @saved="loadTools"
    />
    <ImportToolsDialog
      v-if="selectedProjectId"
      v-model:visible="importVisible"
      :project-id="selectedProjectId"
      @imported="loadTools"
    />
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { ElMessage, ElMessageBox } from 'element-plus'
import { ArrowDown } from '@element-plus/icons-vue'
import {
  api,
  ApiError,
  fetchAllTools,
  formatTime,
  type ExportFormat,
  type Project,
  type Tool,
} from '@/api/client'
import ToolEditorDialog from '@/components/ToolEditorDialog.vue'
import ImportToolsDialog from '@/components/ImportToolsDialog.vue'

const route = useRoute()
const router = useRouter()

const projects = ref<Project[]>([])
const selectedProjectId = ref<number | null>(null)
const tools = ref<Tool[]>([])
const keyword = ref('')
const categoryFilter = ref('')
const loading = ref(false)
const error = ref('')

const editorVisible = ref(false)
const editingTool = ref<Tool | null>(null)
const importVisible = ref(false)

const categories = computed(() => [...new Set(tools.value.map((t) => t.category))].sort())

const filteredTools = computed(() => {
  const kw = keyword.value.trim().toLowerCase()
  return tools.value.filter((t) => {
    if (categoryFilter.value && t.category !== categoryFilter.value) return false
    if (kw && !t.name.toLowerCase().includes(kw) && !t.description.toLowerCase().includes(kw)) return false
    return true
  })
})

const groupedTools = computed(() => {
  const groups = new Map<string, Tool[]>()
  for (const t of filteredTools.value) {
    const list = groups.get(t.category) ?? []
    list.push(t)
    groups.set(t.category, list)
  }
  return [...groups.entries()]
    .sort(([a], [b]) => a.localeCompare(b, 'zh-CN'))
    .map(([category, items]) => ({ category, items }))
})

// 类别默认展开策略：总数不多时全展开；数量大时只展开第一组，
// 其余表格等用户展开时才挂载，避免大 DOM 让虚拟机浏览器无响应。
const expandedCategories = ref<string[]>([])
const expansionInitialized = ref(false)

function isFiltering() {
  return keyword.value.trim() !== '' || categoryFilter.value !== ''
}

function syncExpandedCategories(forceDefault = false) {
  const categories = groupedTools.value.map((group) => group.category)
  if (isFiltering()) {
    // 搜索/筛选时自动展开所有有结果的组，用户不用逐组点开找结果。
    expandedCategories.value = categories
    return
  }
  if (forceDefault || !expansionInitialized.value) {
    expandedCategories.value = filteredTools.value.length <= 30 ? categories : categories.slice(0, 1)
    expansionInitialized.value = categories.length > 0
    return
  }
  // 普通刷新（导入/编辑/删除后）保留用户当前展开状态，只剔除已不存在的类别。
  expandedCategories.value = expandedCategories.value.filter((category) =>
    categories.includes(category),
  )
}

watch([keyword, categoryFilter], ([nextKeyword, nextCategory], [prevKeyword, prevCategory]) => {
  const wasFiltering = prevKeyword.trim() !== '' || prevCategory !== ''
  const nowFiltering = nextKeyword.trim() !== '' || nextCategory !== ''
  // 清除筛选后回到默认展开策略，避免所有组保持展开继续拖慢页面。
  syncExpandedCategories(wasFiltering && !nowFiltering)
})

watch(groupedTools, () => syncExpandedCategories())

function resetExpansion() {
  expandedCategories.value = []
  expansionInitialized.value = false
}

function paramSummary(tool: Tool): string {
  const props = tool.parameters?.properties as Record<string, { type?: string }> | undefined
  if (!props || Object.keys(props).length === 0) return '（无参数）'
  const required = new Set((tool.parameters?.required as string[] | undefined) ?? [])
  return Object.entries(props)
    .map(([name, schema]) => `${name}${required.has(name) ? '*' : ''}: ${schema?.type ?? 'any'}`)
    .join(', ')
}

async function loadProjects() {
  const list = await api.listProjects(1, 100)
  projects.value = list.items
}

async function loadTools() {
  if (!selectedProjectId.value) {
    tools.value = []
    return
  }
  loading.value = true
  error.value = ''
  try {
    tools.value = await fetchAllTools(selectedProjectId.value)
  } catch (e) {
    error.value = e instanceof Error ? e.message : '加载失败'
  } finally {
    loading.value = false
  }
}

function onProjectChange(id: number) {
  resetExpansion()
  selectedProjectId.value = id
  localStorage.setItem('tds:lastProjectId', String(id))
  router.replace(`/projects/${id}/tools`)
  loadTools()
}

async function init() {
  loading.value = true
  try {
    await loadProjects()
    const routeId = Number(route.params.projectId)
    const savedId = Number(localStorage.getItem('tds:lastProjectId'))
    const exists = (id: number) => projects.value.some((p) => p.id === id)
    selectedProjectId.value = exists(routeId)
      ? routeId
      : exists(savedId)
        ? savedId
        : (projects.value[0]?.id ?? null)
    await loadTools()
  } catch (e) {
    error.value = e instanceof Error ? e.message : '加载失败'
  } finally {
    loading.value = false
  }
}

watch(
  () => route.params.projectId,
  (value) => {
    const id = Number(value)
    if (id && id !== selectedProjectId.value && projects.value.some((p) => p.id === id)) {
      resetExpansion()
      selectedProjectId.value = id
      loadTools()
    }
  },
)

function openCreate() {
  editingTool.value = null
  editorVisible.value = true
}

function openEdit(row: Tool) {
  editingTool.value = row
  editorVisible.value = true
}

async function confirmDelete(row: Tool) {
  const impact =
    row.sample_count > 0
      ? `Tool「${row.name}」有关联样本 ${row.sample_count} 条，删除将同时删除这些样本。`
      : `确定删除 Tool「${row.name}」吗？`
  try {
    await ElMessageBox.confirm(`${impact}此操作不可恢复。`, '删除 Tool', {
      type: 'warning',
      confirmButtonText: row.sample_count > 0 ? '确认级联删除' : '删除',
      cancelButtonText: '取消',
    })
  } catch {
    return
  }
  try {
    await api.deleteTool(row.id, row.sample_count > 0)
    ElMessage.success('Tool 已删除')
    await loadTools()
  } catch (e) {
    // 服务端发现关联样本时返回冲突，二次确认后带 force 重试。
    if (e instanceof ApiError && e.code === 'CONFLICT') {
      const count = e.details.find((d) => d.path === 'sample_count')?.message ?? row.sample_count
      try {
        await ElMessageBox.confirm(
          `Tool「${row.name}」有关联样本 ${count} 条，确定连同这些样本一起删除吗？此操作不可恢复。`,
          '确认级联删除',
          { type: 'warning', confirmButtonText: '确认级联删除', cancelButtonText: '取消' },
        )
      } catch {
        return
      }
      try {
        await api.deleteTool(row.id, true)
        ElMessage.success('Tool 及关联样本已删除')
        await loadTools()
        return
      } catch (forceError) {
        ElMessage.error(forceError instanceof ApiError ? forceError.displayText() : '删除失败')
        return
      }
    }
    ElMessage.error(e instanceof ApiError ? e.displayText() : '删除失败')
  }
}

async function exportJson(format: ExportFormat) {
  if (!selectedProjectId.value) return
  try {
    const data = await api.exportTools(selectedProjectId.value, format)
    if (data.length === 0) {
      ElMessage.warning('该项目暂无 Tool 可导出')
      return
    }
    const blob = new Blob([JSON.stringify(data, null, 2) + '\n'], { type: 'application/json' })
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    a.download = `tools-${format}.json`
    a.click()
    URL.revokeObjectURL(url)
    ElMessage.success(`已导出 ${data.length} 个 Tool（${format} 格式）`)
  } catch (e) {
    ElMessage.error(e instanceof ApiError ? e.displayText() : '导出失败')
  }
}

onMounted(init)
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
.toolbar-right {
  display: flex;
  gap: 10px;
  flex-wrap: wrap;
}
.block {
  margin-bottom: 16px;
}
.tools-collapse {
  border-top: 0;
}
.tool-group {
  background: #fff;
  border: 1px solid #e4e7ed;
  border-radius: 4px;
  margin-bottom: 16px;
  padding: 0 16px;
}
.tool-group :deep(.el-collapse-item__header) {
  border-bottom: 0;
  font-size: 15px;
}
.tool-group :deep(.el-collapse-item__wrap) {
  border-bottom: 0;
}
.tool-group :deep(.el-collapse-item__content) {
  padding-bottom: 16px;
}
.description-text {
  display: block;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.group-title {
  font-weight: 600;
}
.group-count {
  color: #909399;
  font-size: 13px;
  margin-left: 8px;
}
.tool-name {
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: 13px;
}
</style>
