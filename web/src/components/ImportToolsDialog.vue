<template>
  <el-dialog
    :model-value="visible"
    title="导入 Tools JSON"
    width="760px"
    top="6vh"
    class="import-tools-dialog"
    modal-class="import-tools-overlay"
    :transition="{ name: 'none', css: false, duration: 0 }"
    @update:model-value="$emit('update:visible', $event)"
    @open="init"
  >
    <p class="hint">
      粘贴 OpenAI Function Calling 风格的 Tools JSON 数组，或选择文件导入。逐条校验：合法条目入库，
      非法/重名条目报告原因且不影响其他条目（重名不覆盖已有 Tool）。
    </p>
    <div class="toolbar">
      <el-button size="small" @click="fileInput?.click()">选择 JSON 文件</el-button>
      <span v-if="fileName" class="file-name">{{ fileName }}</span>
      <input ref="fileInput" type="file" accept=".json,application/json" hidden @change="onFileChange" />
    </div>
    <div v-if="largeFileSummary" class="large-file-summary">
      <div>
        <div class="large-file-name">{{ largeFileSummary.name }}</div>
        <div class="large-file-meta">
          {{ formatFileSize(largeFileSummary.size) }} ·
          <template v-if="largeFileSummary.count !== null">
            已解析 {{ largeFileSummary.count }} 条 Tool 定义
          </template>
          <template v-else>未能解析条目数，导入时会报告具体错误</template>
        </div>
        <div class="large-file-note">文件较大，已跳过全文预览以免浏览器卡顿，可直接开始导入。</div>
      </div>
      <el-button size="small" @click="clearLargeFile">清除</el-button>
    </div>
    <el-input
      v-else
      v-model="jsonText"
      type="textarea"
      :rows="12"
      class="json-editor"
      spellcheck="false"
      placeholder='[{"type":"function","function":{"name":"set_wifi","description":"Enable or disable Wi-Fi.","parameters":{"type":"object","properties":{"enabled":{"type":"boolean"}},"required":["enabled"]}}}]'
    />
    <el-alert v-if="error" type="error" :title="error" show-icon :closable="false" class="block-top" />

    <template v-if="result">
      <el-alert
        :type="result.failed_count === 0 ? 'success' : 'warning'"
        :title="`导入完成：共 ${result.total} 条，成功 ${result.success_count} 条，失败 ${result.failed_count} 条`"
        show-icon
        :closable="false"
        class="block-top"
      />
      <el-table v-if="failures.length" :data="failures" size="small" class="block-top" max-height="220">
        <el-table-column label="序号" width="70">
          <template #default="{ row }">{{ row.index + 1 }}</template>
        </el-table-column>
        <el-table-column prop="name" label="名称" width="180" />
        <el-table-column prop="error" label="失败原因" />
      </el-table>
    </template>

    <template #footer>
      <el-button @click="$emit('update:visible', false)">{{ result ? '完成' : '取消' }}</el-button>
      <el-button type="primary" :loading="importing" :disabled="!hasImportContent" @click="doImport">
        开始导入
      </el-button>
    </template>
  </el-dialog>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { ElMessage } from 'element-plus'
import { api, ApiError, type ImportResult } from '@/api/client'

const props = defineProps<{ visible: boolean; projectId: number }>()
const emit = defineEmits<{
  'update:visible': [boolean]
  imported: []
}>()

const LARGE_FILE_THRESHOLD = 50 * 1024

interface LargeFileSummary {
  name: string
  size: number
  count: number | null
}

const jsonText = ref('')
const fileName = ref('')
const fileInput = ref<HTMLInputElement | null>(null)
const importing = ref(false)
const error = ref('')
const result = ref<ImportResult | null>(null)
const largeFileSummary = ref<LargeFileSummary | null>(null)
// 大文件全文只保存在普通变量中，不进入响应式状态，也不绑到 textarea 渲染。
let largeFileText = ''

const failures = computed(() => result.value?.results.filter((r) => !r.success) ?? [])
const hasImportContent = computed(
  () => largeFileSummary.value !== null || jsonText.value.trim() !== '',
)

function init() {
  jsonText.value = ''
  fileName.value = ''
  error.value = ''
  result.value = null
  clearLargeFile()
}

function clearLargeFile() {
  largeFileText = ''
  largeFileSummary.value = null
  if (fileName.value) fileName.value = ''
}

function countImportItems(text: string): number | null {
  try {
    const parsed: unknown = JSON.parse(text)
    if (Array.isArray(parsed)) return parsed.length
    if (
      parsed !== null &&
      typeof parsed === 'object' &&
      Array.isArray((parsed as { tools?: unknown }).tools)
    ) {
      return (parsed as { tools: unknown[] }).tools.length
    }
  } catch {
    return null
  }
  return null
}

function formatFileSize(size: number): string {
  if (size < 1024) return `${size} B`
  if (size < 1024 * 1024) return `${(size / 1024).toFixed(1)} KB`
  return `${(size / 1024 / 1024).toFixed(2)} MB`
}

async function onFileChange(event: Event) {
  const input = event.target as HTMLInputElement
  const file = input.files?.[0]
  input.value = ''
  if (!file) return
  if (file.size > 5 * 1024 * 1024) {
    error.value = '文件过大，不能超过 5 MB'
    return
  }
  const text = await file.text()
  fileName.value = file.name
  error.value = ''
  result.value = null
  if (file.size > LARGE_FILE_THRESHOLD) {
    largeFileText = text
    largeFileSummary.value = {
      name: file.name,
      size: file.size,
      count: countImportItems(text),
    }
    jsonText.value = ''
    return
  }
  clearLargeFile()
  fileName.value = file.name
  jsonText.value = text
}

async function doImport() {
  error.value = ''
  result.value = null
  const content = largeFileSummary.value ? largeFileText : jsonText.value
  // 先本地检查 JSON 语法，给出更友好的提示。
  try {
    JSON.parse(content)
  } catch (e) {
    error.value = 'JSON 语法错误：' + (e instanceof Error ? e.message : String(e))
    return
  }
  importing.value = true
  try {
    result.value = await api.importTools(props.projectId, content)
    if (result.value.success_count > 0) {
      ElMessage.success(`成功导入 ${result.value.success_count} 个 Tool`)
      emit('imported')
    }
  } catch (e) {
    error.value = e instanceof ApiError ? e.displayText() : '导入失败'
  } finally {
    importing.value = false
  }
}
</script>

<style scoped>
.hint {
  color: #606266;
  font-size: 13px;
  line-height: 1.6;
  margin-top: 0;
}
.toolbar {
  display: flex;
  align-items: center;
  gap: 12px;
  margin-bottom: 10px;
}
.file-name {
  color: #909399;
  font-size: 13px;
}
.json-editor :deep(textarea) {
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: 13px;
  line-height: 1.5;
}
.large-file-summary {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 16px;
  padding: 14px 16px;
  border: 1px solid #dcdfe6;
  border-radius: 4px;
  background: #f5f7fa;
}
.large-file-name {
  font-weight: 600;
  word-break: break-all;
}
.large-file-meta {
  color: #606266;
  font-size: 13px;
  margin-top: 4px;
}
.large-file-note {
  color: #909399;
  font-size: 13px;
  margin-top: 6px;
}
/* 虚拟机弱 GPU 下弹窗动画会触发整页合成重绘，导入弹窗直接无动画打开/关闭。 */
:global(.import-tools-overlay),
:global(.import-tools-overlay .el-overlay-dialog),
:global(.import-tools-overlay .el-dialog) {
  animation: none !important;
  transition: none !important;
}
.block-top {
  margin-top: 12px;
}
</style>
