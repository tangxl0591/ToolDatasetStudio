<template>
  <el-table
    v-loading="loading"
    :data="samples"
    :empty-text="emptyText"
    @selection-change="$emit('selection-change', $event)"
  >
    <el-table-column v-if="selectable" type="selection" width="44" />
    <el-table-column label="用户输入" min-width="240">
      <template #default="{ row }">
        <div>{{ row.user_text }}</div>
        <div class="flags">
          <el-tag v-if="row.sample_type === 'negative'" type="info" size="small">负样本</el-tag>
          <el-tag v-if="row.is_conflict" type="danger" size="small">冲突</el-tag>
          <el-tag v-if="row.is_near_duplicate" type="warning" size="small">近似重复</el-tag>
        </div>
      </template>
    </el-table-column>
    <el-table-column label="目标调用" min-width="240">
      <template #default="{ row }">
        <template v-if="row.sample_type === 'negative'">
          <span class="muted">不调用 Tool</span>
          <div class="assistant">{{ row.assistant_text }}</div>
        </template>
        <template v-else>
          <code class="tool-name">{{ row.tool_name || '（未知 Tool）' }}</code>
          <code class="args">{{ JSON.stringify(row.arguments) }}</code>
        </template>
      </template>
    </el-table-column>
    <el-table-column label="语言/类型/来源" width="150">
      <template #default="{ row }">
        {{ languageLabels[row.language] ?? row.language }}<br />
        {{ sampleTypeLabels[row.sample_type] ?? row.sample_type }}<br />
        <span class="muted">{{ sourceLabels[row.source] ?? row.source }}</span>
      </template>
    </el-table-column>
    <el-table-column label="状态" width="105">
      <template #default="{ row }">
        <el-tag :type="statusTagType(row.status)">{{ statusLabels[row.status] ?? row.status }}</el-tag>
      </template>
    </el-table-column>
    <el-table-column label="校验结果" min-width="220">
      <template #default="{ row }">
        <el-tag v-if="row.validation.valid" type="success" size="small">校验通过</el-tag>
        <el-tag v-else type="danger" size="small">校验失败</el-tag>
        <div v-for="err in row.validation.errors" :key="err.path + err.message" class="error-text">
          {{ err.path }}：{{ err.message }}
        </div>
        <div v-for="warning in row.validation.warnings ?? []" :key="warning" class="warning-text">
          {{ warning }}
        </div>
      </template>
    </el-table-column>
    <el-table-column label="创建时间" width="150">
      <template #default="{ row }">{{ formatTime(row.created_at) }}</template>
    </el-table-column>
    <el-table-column label="操作" width="230" fixed="right">
      <template #default="{ row }">
        <el-button
          v-if="reviewActions"
          link
          type="success"
          :disabled="row.is_conflict || !row.validation.valid || row.status === 'approved'"
          @click="$emit('review', 'approve', row)"
        >
          通过
        </el-button>
        <el-button
          v-if="reviewActions"
          link
          type="danger"
          :disabled="row.status === 'rejected'"
          @click="$emit('review', 'reject', row)"
        >
          拒绝
        </el-button>
        <el-button link type="primary" @click="$emit('edit', row)">编辑</el-button>
        <el-button link @click="$emit('validate', row)">重校验</el-button>
        <el-button link type="danger" @click="$emit('delete', row)">删除</el-button>
      </template>
    </el-table-column>
  </el-table>
</template>

<script setup lang="ts">
import {
  formatTime,
  languageLabels,
  sampleTypeLabels,
  sourceLabels,
  statusLabels,
  statusTagType,
  type Sample,
} from '@/api/client'

withDefaults(
  defineProps<{
    samples: Sample[]
    loading?: boolean
    selectable?: boolean
    reviewActions?: boolean
    emptyText?: string
  }>(),
  { loading: false, selectable: true, reviewActions: false, emptyText: '暂无样本' },
)

defineEmits<{
  'selection-change': [rows: Sample[]]
  edit: [row: Sample]
  delete: [row: Sample]
  validate: [row: Sample]
  review: [action: 'approve' | 'reject', row: Sample]
}>()
</script>

<style scoped>
.flags {
  display: flex;
  gap: 6px;
  margin-top: 6px;
  flex-wrap: wrap;
}
.tool-name {
  font-weight: 600;
}
.args {
  display: block;
  color: #606266;
  margin-top: 4px;
  word-break: break-all;
}
.assistant {
  color: #606266;
  margin-top: 4px;
}
.muted {
  color: #909399;
}
.error-text {
  color: #f56c6c;
  font-size: 12px;
  line-height: 1.5;
  margin-top: 4px;
}
.warning-text {
  color: #e6a23c;
  font-size: 12px;
  line-height: 1.5;
  margin-top: 4px;
}
</style>
