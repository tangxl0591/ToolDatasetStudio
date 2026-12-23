<template>
  <div>
    <h2 class="page-title">概览</h2>

    <el-alert v-if="error" type="error" :title="error" show-icon :closable="false" class="block" />

    <el-row :gutter="16" class="block">
      <el-col :span="6">
        <el-card shadow="never">
          <div class="stat-label">项目数</div>
          <div class="stat-value">{{ stats?.project_count ?? '—' }}</div>
        </el-card>
      </el-col>
      <el-col :span="6">
        <el-card shadow="never">
          <div class="stat-label">Tool 总数</div>
          <div class="stat-value">{{ stats?.tool_count ?? '—' }}</div>
        </el-card>
      </el-col>
      <el-col :span="6">
        <el-card shadow="never">
          <div class="stat-label">样本总数</div>
          <div class="stat-value">{{ stats?.sample_count ?? '—' }}</div>
        </el-card>
      </el-col>
      <el-col :span="6">
        <el-card shadow="never">
          <div class="stat-label">待审核</div>
          <div class="stat-value">{{ stats?.pending_review_count ?? '—' }}</div>
        </el-card>
      </el-col>
    </el-row>
    <el-row :gutter="16" class="block">
      <el-col :span="6">
        <el-card shadow="never">
          <div class="stat-label">已通过</div>
          <div class="stat-value">{{ stats?.approved_count ?? '—' }}</div>
        </el-card>
      </el-col>
      <el-col :span="6">
        <el-card shadow="never">
          <div class="stat-label">已拒绝</div>
          <div class="stat-value">{{ stats?.rejected_count ?? '—' }}</div>
        </el-card>
      </el-col>
      <el-col :span="6">
        <el-card shadow="never">
          <div class="stat-label">校验失败</div>
          <div class="stat-value">{{ stats?.validation_failed_count ?? '—' }}</div>
        </el-card>
      </el-col>
      <el-col :span="6">
        <el-card shadow="never">
          <div class="stat-label">冲突样本</div>
          <div class="stat-value">{{ stats?.conflict_count ?? '—' }}</div>
        </el-card>
      </el-col>
    </el-row>

    <el-card shadow="never" class="block">
      <template #header>
        <div class="card-header">
          <span>项目</span>
          <el-button type="primary" size="small" @click="$router.push('/projects')">管理项目</el-button>
        </div>
      </template>
      <el-table v-loading="loading" :data="projects" empty-text="还没有项目，先到「项目」页创建一个">
        <el-table-column prop="name" label="名称" min-width="200" />
        <el-table-column prop="description" label="说明" min-width="260" show-overflow-tooltip />
        <el-table-column prop="tool_count" label="Tool 数" width="100" />
        <el-table-column prop="sample_count" label="样本数" width="100" />
        <el-table-column prop="pending_review_count" label="待审核" width="100" />
        <el-table-column label="更新时间" width="170">
          <template #default="{ row }">{{ formatTime(row.updated_at) }}</template>
        </el-table-column>
        <el-table-column label="操作" width="140">
          <template #default="{ row }">
            <el-button link type="primary" @click="$router.push(`/projects/${row.id}/tools`)">
              进入项目
            </el-button>
          </template>
        </el-table-column>
      </el-table>
    </el-card>
  </div>
</template>

<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { api, formatTime, type Project, type StatsOverview } from '@/api/client'

const stats = ref<StatsOverview | null>(null)
const projects = ref<Project[]>([])
const loading = ref(false)
const error = ref('')

onMounted(async () => {
  loading.value = true
  try {
    const [s, list] = await Promise.all([api.statsOverview(), api.listProjects(1, 10)])
    stats.value = s
    projects.value = list.items
  } catch (e) {
    error.value = e instanceof Error ? e.message : '加载失败'
  } finally {
    loading.value = false
  }
})
</script>

<style scoped>
.page-title {
  margin: 0 0 16px;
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
.card-header {
  display: flex;
  justify-content: space-between;
  align-items: center;
}
</style>
