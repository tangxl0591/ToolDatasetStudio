<template>
  <div>
    <div class="toolbar">
      <h2 class="page-title">数据审核</h2>
      <ProjectPicker v-model="projectId" @loaded="onProjectsLoaded" />
    </div>

    <el-alert v-if="error" type="error" :title="error" show-icon :closable="false" class="block" />
    <el-empty v-if="projectsLoaded && projects.length === 0" description="还没有项目">
      <el-button type="primary" @click="$router.push('/projects')">去创建项目</el-button>
    </el-empty>

    <template v-else>
      <el-row :gutter="16" class="block">
        <el-col :span="6">
          <el-card shadow="never">
            <div class="stat-label">待审核</div>
            <div class="stat-value">{{ counts.pending_review ?? 0 }}</div>
          </el-card>
        </el-col>
        <el-col :span="6">
          <el-card shadow="never">
            <div class="stat-label">已通过</div>
            <div class="stat-value">{{ counts.approved ?? 0 }}</div>
          </el-card>
        </el-col>
        <el-col :span="6">
          <el-card shadow="never">
            <div class="stat-label">已拒绝</div>
            <div class="stat-value">{{ counts.rejected ?? 0 }}</div>
          </el-card>
        </el-col>
        <el-col :span="6">
          <el-card shadow="never">
            <div class="stat-label">草稿（多为校验失败）</div>
            <div class="stat-value">{{ counts.draft ?? 0 }}</div>
          </el-card>
        </el-col>
      </el-row>

      <el-card shadow="never" class="block">
        <div class="filters">
          <el-select v-model="filters.status" style="width: 150px" @change="search">
            <el-option label="待审核" value="pending_review" />
            <el-option label="全部状态" value="" />
            <el-option label="已通过" value="approved" />
            <el-option label="已拒绝" value="rejected" />
            <el-option label="草稿" value="draft" />
            <el-option label="已校验" value="validated" />
          </el-select>
          <el-select v-model="filters.tool_id" placeholder="全部 Tool" clearable style="width: 210px">
            <el-option label="负样本（无 Tool）" value="none" />
            <el-option v-for="tool in tools" :key="tool.id" :label="tool.name" :value="tool.id" />
          </el-select>
          <el-select v-model="filters.language" placeholder="全部语言" clearable style="width: 130px">
            <el-option v-for="(label, value) in languageLabels" :key="value" :label="label" :value="value" />
          </el-select>
          <el-select v-model="filters.sample_type" placeholder="全部类型" clearable style="width: 150px">
            <el-option
              v-for="(label, value) in sampleTypeLabels"
              :key="value"
              :label="label"
              :value="value"
            />
          </el-select>
          <el-input
            v-model="filters.keyword"
            placeholder="搜索用户输入或 Tool 名"
            clearable
            style="width: 230px"
            @keyup.enter="search"
          />
          <el-checkbox v-model="filters.conflict">只看冲突</el-checkbox>
          <el-button type="primary" @click="search">查询</el-button>
        </div>
        <div class="batch-bar">
          <span>已选 {{ selected.length }} 条</span>
          <el-button size="small" type="success" :disabled="selected.length === 0" @click="batch('approve')">
            批量通过
          </el-button>
          <el-button size="small" type="danger" :disabled="selected.length === 0" @click="batch('reject')">
            批量拒绝
          </el-button>
          <el-button size="small" :disabled="selected.length === 0" @click="batch('revalidate')">
            批量重校验
          </el-button>
          <el-button
            size="small"
            type="danger"
            plain
            :disabled="selected.length === 0"
            @click="batchDelete"
          >
            批量删除（{{ selected.length }}）
          </el-button>
          <span class="batch-divider">|</span>
          <el-button
            size="small"
            type="success"
            plain
            :disabled="total === 0"
            :loading="reviewingAll"
            @click="batchAll('approve')"
          >
            全部通过（{{ total }}）
          </el-button>
          <el-button
            size="small"
            type="danger"
            plain
            :disabled="total === 0"
            :loading="reviewingAll"
            @click="batchAll('reject')"
          >
            全部拒绝（{{ total }}）
          </el-button>
          <span class="hint">冲突或校验失败的样本不能通过，批量结果会逐条说明。</span>
        </div>
        <SampleTable
          :samples="samples"
          :loading="loading"
          review-actions
          empty-text="当前筛选下暂无样本"
          @selection-change="selected = $event"
          @edit="openEdit"
          @delete="confirmDelete"
          @validate="validateOne"
          @review="reviewOne"
        />
        <el-pagination
          v-model:current-page="page"
          v-model:page-size="pageSize"
          :total="total"
          :page-sizes="[10, 20, 50, 100]"
          layout="total, sizes, prev, pager, next"
          class="pagination"
          @current-change="loadSamples"
          @size-change="search"
        />
      </el-card>
    </template>

    <SampleEditorDialog
      v-if="projectId"
      v-model:visible="editorVisible"
      :project-id="projectId"
      :tools="tools"
      :sample="editingSample"
      @saved="refreshAll"
    />
  </div>
</template>

<script setup lang="ts">
import { reactive, ref, watch } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import {
  api,
  ApiError,
  fetchAllTools,
  languageLabels,
  sampleTypeLabels,
  type Project,
  type Sample,
  type SampleFilters,
  type Tool,
} from '@/api/client'
import ProjectPicker from '@/components/ProjectPicker.vue'
import SampleEditorDialog from '@/components/SampleEditorDialog.vue'
import SampleTable from '@/components/SampleTable.vue'

const projectId = ref<number | null>(null)
const projects = ref<Project[]>([])
const projectsLoaded = ref(false)
const tools = ref<Tool[]>([])
const samples = ref<Sample[]>([])
const selected = ref<Sample[]>([])
const counts = ref<Record<string, number>>({})
const loading = ref(false)
const error = ref('')
const page = ref(1)
const pageSize = ref(20)
const total = ref(0)
const reviewingAll = ref(false)
// 已查询的筛选快照：全部通过/拒绝按它执行，与列表 total 同口径。
const appliedFilters = ref<SampleFilters>({})
const editorVisible = ref(false)
const editingSample = ref<Sample | null>(null)

const filters = reactive({
  tool_id: '' as number | string,
  status: 'pending_review',
  language: '',
  sample_type: '',
  keyword: '',
  conflict: false,
})

function onProjectsLoaded(list: Project[]) {
  projects.value = list
  projectsLoaded.value = true
}

async function loadCounts() {
  if (!projectId.value) return
  // 用各状态 total 统计当前项目（列表接口 total 即该状态数量）。
  const statuses = ['pending_review', 'approved', 'rejected', 'draft', 'validated']
  const results = await Promise.all(
    statuses.map((status) => api.listSamples(projectId.value!, 1, 1, { status })),
  )
  const next: Record<string, number> = {}
  statuses.forEach((status, i) => {
    next[status] = results[i].total
  })
  counts.value = next
}

function currentFilters(): SampleFilters {
  return {
    tool_id: filters.tool_id === '' ? undefined : filters.tool_id,
    status: filters.status || undefined,
    language: filters.language || undefined,
    sample_type: filters.sample_type || undefined,
    keyword: filters.keyword.trim() || undefined,
    conflict: filters.conflict,
  }
}

async function loadSamples() {
  if (!projectId.value) return
  loading.value = true
  error.value = ''
  try {
    appliedFilters.value = currentFilters()
    const list = await api.listSamples(projectId.value, page.value, pageSize.value, appliedFilters.value)
    samples.value = list.items
    total.value = list.total
    selected.value = []
  } catch (e) {
    error.value = e instanceof Error ? e.message : '加载样本失败'
  } finally {
    loading.value = false
  }
}

async function refreshAll() {
  await Promise.all([loadSamples(), loadCounts()])
}

watch(projectId, async () => {
  page.value = 1
  tools.value = projectId.value ? await fetchAllTools(projectId.value) : []
  await refreshAll()
})

function search() {
  page.value = 1
  void loadSamples()
}

function openEdit(row: Sample) {
  editingSample.value = row
  editorVisible.value = true
}

async function confirmDelete(row: Sample) {
  try {
    await ElMessageBox.confirm(`确定删除样本「${row.user_text}」吗？此操作不可恢复。`, '删除样本', {
      type: 'warning',
      confirmButtonText: '删除',
      cancelButtonText: '取消',
    })
  } catch {
    return
  }
  try {
    await api.deleteSample(row.id)
    ElMessage.success('样本已删除')
    await refreshAll()
  } catch (e) {
    ElMessage.error(e instanceof ApiError ? e.displayText() : '删除失败')
  }
}

async function validateOne(row: Sample) {
  try {
    const result = await api.validateSample(row.id)
    if (result.validation.valid) ElMessage.success('校验通过')
    else ElMessage.warning('校验未通过，请查看校验结果')
    await refreshAll()
  } catch (e) {
    ElMessage.error(e instanceof ApiError ? e.displayText() : '校验失败')
  }
}

async function reviewOne(action: 'approve' | 'reject', row: Sample) {
  if (!projectId.value) return
  if (action === 'reject') {
    try {
      await ElMessageBox.confirm(`确定拒绝样本「${row.user_text}」吗？`, '拒绝样本', {
        type: 'warning',
        confirmButtonText: '拒绝',
        cancelButtonText: '取消',
      })
    } catch {
      return
    }
  }
  try {
    const result = await api.batchReview(projectId.value, [row.id], action)
    const item = result.results[0]
    if (item?.success) {
      ElMessage.success(action === 'approve' ? '样本已通过' : '样本已拒绝')
    } else {
      ElMessage.warning(item?.error ?? '操作失败')
    }
    await refreshAll()
  } catch (e) {
    ElMessage.error(e instanceof ApiError ? e.displayText() : '操作失败')
  }
}

async function batch(action: 'approve' | 'reject' | 'revalidate') {
  if (!projectId.value || selected.value.length === 0) return
  if (action === 'reject') {
    try {
      await ElMessageBox.confirm(
        `确定批量拒绝选中的 ${selected.value.length} 条样本吗？`,
        '批量拒绝',
        { type: 'warning', confirmButtonText: '拒绝', cancelButtonText: '取消' },
      )
    } catch {
      return
    }
  }
  try {
    const result = await api.batchReview(
      projectId.value,
      selected.value.map((s) => s.id),
      action,
    )
    const failed = result.results.filter((r) => !r.success)
    if (failed.length === 0) {
      ElMessage.success(`批量操作完成：成功 ${result.success_count} 条`)
    } else {
      ElMessage.warning(
        `成功 ${result.success_count} 条，失败 ${result.failed_count} 条：` +
          failed.map((r) => `#${r.id} ${r.error}`).join('；'),
      )
    }
    await refreshAll()
  } catch (e) {
    ElMessage.error(e instanceof ApiError ? e.displayText() : '批量操作失败')
  }
}

async function batchAll(action: 'approve' | 'reject') {
  if (!projectId.value || total.value === 0) return
  const label = action === 'approve' ? '全部通过' : '全部拒绝'
  const note =
    action === 'approve' ? '冲突或校验失败的样本将跳过。' : '筛选命中的样本将全部置为已拒绝。'
  try {
    await ElMessageBox.confirm(
      `确定${label}当前筛选下的 ${total.value} 条样本吗？${note}`,
      label,
      { type: 'warning', confirmButtonText: label, cancelButtonText: '取消' },
    )
  } catch {
    return
  }
  reviewingAll.value = true
  try {
    const result = await api.batchReviewAll(projectId.value, action, appliedFilters.value)
    const reasons: string[] = []
    if (result.skipped_reasons.conflict > 0) reasons.push(`冲突 ${result.skipped_reasons.conflict} 条`)
    if (result.skipped_reasons.validation_failed > 0)
      reasons.push(`校验失败 ${result.skipped_reasons.validation_failed} 条`)
    const skippedText =
      result.skipped_count > 0
        ? `，跳过 ${result.skipped_count} 条${reasons.length ? `（${reasons.join('、')}）` : ''}`
        : ''
    if (result.failed_count > 0) {
      ElMessage.warning(`${label}完成：成功 ${result.success_count} 条${skippedText}，失败 ${result.failed_count} 条`)
    } else {
      ElMessage.success(`${label}完成：成功 ${result.success_count} 条${skippedText}`)
    }
    page.value = 1
    await refreshAll()
  } catch (e) {
    ElMessage.error(e instanceof ApiError ? e.displayText() : `${label}失败`)
  } finally {
    reviewingAll.value = false
  }
}

async function batchDelete() {
  if (!projectId.value || selected.value.length === 0) return
  try {
    await ElMessageBox.confirm(
      `确定删除选中的 ${selected.value.length} 条样本吗？此操作不可恢复。`,
      '批量删除',
      { type: 'warning', confirmButtonText: '删除', cancelButtonText: '取消' },
    )
  } catch {
    return
  }
  try {
    const result = await api.batchDeleteSamples(
      projectId.value,
      selected.value.map((s) => s.id),
    )
    const failed = result.results.filter((r) => !r.success)
    if (failed.length === 0) {
      ElMessage.success(`已删除 ${result.success_count} 条样本`)
    } else {
      ElMessage.warning(
        `删除成功 ${result.success_count} 条，失败 ${result.failed_count} 条：` +
          failed.map((r) => `#${r.id} ${r.error}`).join('；'),
      )
    }
    await refreshAll()
  } catch (e) {
    ElMessage.error(e instanceof ApiError ? e.displayText() : '批量删除失败')
  }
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
.stat-label {
  color: #909399;
  font-size: 13px;
}
.stat-value {
  font-size: 32px;
  font-weight: 600;
  margin-top: 6px;
}
.filters {
  display: flex;
  gap: 10px;
  flex-wrap: wrap;
  align-items: center;
  margin-bottom: 12px;
}
.batch-bar {
  display: flex;
  gap: 10px;
  align-items: center;
  margin-bottom: 12px;
  color: #606266;
  flex-wrap: wrap;
}
.batch-divider {
  color: #dcdfe6;
}
.hint {
  color: #909399;
  font-size: 12px;
}
.pagination {
  margin-top: 16px;
  justify-content: flex-end;
}
</style>
