<template>
  <div>
    <div class="toolbar">
      <h2 class="page-title">项目</h2>
      <div class="toolbar-right">
        <el-input
          v-model="keyword"
          placeholder="搜索名称或说明"
          clearable
          style="width: 240px"
          @keyup.enter="search"
          @clear="search"
        />
        <el-button type="primary" @click="openCreate">新建项目</el-button>
      </div>
    </div>

    <el-alert v-if="error" type="error" :title="error" show-icon :closable="false" class="block" />

    <el-card shadow="never">
      <el-table v-loading="loading" :data="projects" empty-text="暂无项目，点击右上角「新建项目」开始">
        <el-table-column prop="name" label="名称" min-width="200" />
        <el-table-column prop="description" label="说明" min-width="300" show-overflow-tooltip />
        <el-table-column prop="tool_count" label="Tool 数" width="100" />
        <el-table-column prop="sample_count" label="样本数" width="100" />
        <el-table-column prop="pending_review_count" label="待审核" width="100" />
        <el-table-column label="更新时间" width="170">
          <template #default="{ row }">{{ formatTime(row.updated_at) }}</template>
        </el-table-column>
        <el-table-column label="操作" width="220" fixed="right">
          <template #default="{ row }">
            <el-button link type="primary" @click="$router.push(`/projects/${row.id}/tools`)">进入项目</el-button>
            <el-button link type="primary" @click="openEdit(row)">编辑</el-button>
            <el-button link type="danger" @click="confirmDelete(row)">删除</el-button>
          </template>
        </el-table-column>
      </el-table>
      <el-pagination
        v-if="total > pageSize"
        class="pagination"
        layout="total, prev, pager, next"
        :total="total"
        :page-size="pageSize"
        :current-page="page"
        @current-change="onPageChange"
      />
    </el-card>

    <el-dialog v-model="dialogVisible" :title="editing ? '编辑项目' : '新建项目'" width="520px">
      <el-form label-width="80px">
        <el-form-item label="名称" required>
          <el-input v-model="form.name" placeholder="例如：Newland PDA Agent" maxlength="100" show-word-limit />
        </el-form-item>
        <el-form-item label="说明">
          <el-input
            v-model="form.description"
            type="textarea"
            :rows="3"
            placeholder="这个项目的用途（可选）"
            maxlength="1000"
            show-word-limit
          />
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="dialogVisible = false">取消</el-button>
        <el-button type="primary" :loading="saving" @click="save">保存</el-button>
      </template>
    </el-dialog>
  </div>
</template>

<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { api, ApiError, formatTime, type Project } from '@/api/client'

const projects = ref<Project[]>([])
const total = ref(0)
const page = ref(1)
const pageSize = 20
const keyword = ref('')
const loading = ref(false)
const error = ref('')

const dialogVisible = ref(false)
const editing = ref<Project | null>(null)
const saving = ref(false)
const form = reactive({ name: '', description: '' })

async function load() {
  loading.value = true
  error.value = ''
  try {
    const list = await api.listProjects(page.value, pageSize, keyword.value.trim())
    projects.value = list.items
    total.value = list.total
  } catch (e) {
    error.value = e instanceof Error ? e.message : '加载失败'
  } finally {
    loading.value = false
  }
}

function search() {
  page.value = 1
  load()
}

function onPageChange(p: number) {
  page.value = p
  load()
}

function openCreate() {
  editing.value = null
  form.name = ''
  form.description = ''
  dialogVisible.value = true
}

function openEdit(row: Project) {
  editing.value = row
  form.name = row.name
  form.description = row.description
  dialogVisible.value = true
}

async function save() {
  if (!form.name.trim()) {
    ElMessage.warning('项目名称不能为空')
    return
  }
  saving.value = true
  try {
    if (editing.value) {
      await api.updateProject(editing.value.id, form.name.trim(), form.description.trim())
      ElMessage.success('项目已更新')
    } else {
      await api.createProject(form.name.trim(), form.description.trim())
      ElMessage.success('项目已创建')
    }
    dialogVisible.value = false
    await load()
  } catch (e) {
    ElMessage.error(e instanceof ApiError ? e.displayText() : '保存失败')
  } finally {
    saving.value = false
  }
}

async function confirmDelete(row: Project) {
  try {
    await ElMessageBox.confirm(
      `确定删除项目「${row.name}」吗？其下 ${row.tool_count} 个 Tool、${row.sample_count} 条样本与生成任务将一并删除，此操作不可恢复。`,
      '删除项目',
      { type: 'warning', confirmButtonText: '删除', cancelButtonText: '取消' },
    )
  } catch {
    return
  }
  try {
    await api.deleteProject(row.id)
    ElMessage.success('项目已删除')
    await load()
  } catch (e) {
    ElMessage.error(e instanceof ApiError ? e.displayText() : '删除失败')
  }
}

onMounted(load)
</script>

<style scoped>
.toolbar {
  display: flex;
  justify-content: space-between;
  align-items: center;
  margin-bottom: 16px;
}
.page-title {
  margin: 0;
  font-size: 20px;
}
.toolbar-right {
  display: flex;
  gap: 12px;
}
.block {
  margin-bottom: 16px;
}
.pagination {
  margin-top: 16px;
  justify-content: flex-end;
}
</style>
