<template>
  <div>
    <div class="toolbar">
      <h2 class="page-title">数据集导出</h2>
      <ProjectPicker v-model="projectId" @loaded="onProjectsLoaded" />
    </div>

    <el-alert v-if="error" type="error" :title="error" show-icon :closable="false" class="block" />
    <el-empty v-if="projectsLoaded && projects.length === 0" description="还没有项目">
      <el-button type="primary" @click="$router.push('/projects')">去创建项目</el-button>
    </el-empty>

    <template v-else>
      <el-card shadow="never" class="block">
        <template #header>导出设置</template>
        <el-form label-width="120px">
          <el-form-item label="导出格式">
            <el-radio-group v-model="format">
              <el-radio value="functiongemma">FunctionGemma 格式</el-radio>
              <el-radio value="openai">OpenAI 格式</el-radio>
            </el-radio-group>
            <div class="hint">
              两种格式结构一致，区别只在 Tool 定义的参数类型大小写：
              FunctionGemma 为大写（STRING / BOOLEAN / OBJECT），可直接喂 FunctionGemma
              训练管线；OpenAI 为标准 JSON Schema 小写（string / boolean / object）。
            </div>
          </el-form-item>
          <el-form-item label="划分比例">
            <span class="ratio-label">训练</span>
            <el-input-number v-model="ratioTrain" :min="0" :max="100" />
            <span class="ratio-label">验证</span>
            <el-input-number v-model="ratioValidation" :min="0" :max="100" />
            <span class="ratio-label">测试</span>
            <el-input-number v-model="ratioTest" :min="0" :max="100" />
            <span class="hint">按规范化文本分组划分，同一说法不会跨集合泄漏。</span>
          </el-form-item>
          <el-form-item label="随机种子">
            <el-input-number v-model="seed" :min="0" :max="999999999" />
            <span class="hint">相同数据与种子重复导出，划分结果一致。</span>
          </el-form-item>
          <el-form-item label="每条样本的 Tools">
            <el-radio-group v-model="toolScope">
              <el-radio value="relevant">目标 Tool + control 工具</el-radio>
              <el-radio value="hard">目标 + 同类别易混淆 + control（约 10 个，推荐）</el-radio>
              <el-radio value="all">项目全部 Tool</el-radio>
            </el-radio-group>
            <div class="hint">
              relevant 只带目标 Tool 与 reject_request / request_clarification（如项目中有），
              文件最小，但模型几乎不用学分辨相似 Tool；hard 每条约 10 个（目标 + 同类别
              易混淆 + control，顺序按种子打乱）；all 每条都带全部 Tool 定义，文件最大。
              负样本导出时转换为 reject_request 调用。
            </div>
          </el-form-item>
          <el-form-item>
            <el-button
              type="primary"
              :loading="exporting"
              :disabled="!projectId || !preview || preview.exportable_count === 0"
              @click="doExport"
            >
              导出数据集（zip）
            </el-button>
            <el-button :disabled="!projectId" :loading="previewLoading" @click="loadPreview">
              刷新预览
            </el-button>
          </el-form-item>
        </el-form>
      </el-card>

      <el-card v-loading="previewLoading" shadow="never" class="block">
        <template #header>导出预览（仅审核通过、无冲突、校验通过的样本可导出）</template>
        <template v-if="preview">
          <el-alert
            v-if="preview.exportable_count === 0"
            type="warning"
            :closable="false"
            show-icon
            title="暂无可导出样本，请先到「数据生成」生成样本，再到「样本管理」审核通过。"
            class="block"
          />
          <el-descriptions :column="4" border>
            <el-descriptions-item label="样本总数">{{ preview.total_samples }}</el-descriptions-item>
            <el-descriptions-item label="可导出">{{ preview.exportable_count }}</el-descriptions-item>
            <el-descriptions-item label="被排除">{{ preview.excluded_count }}</el-descriptions-item>
            <el-descriptions-item label="reject_request 工具">
              {{ preview.has_reject_tool ? '有（负样本将转换）' : '无（负样本将被排除）' }}
            </el-descriptions-item>
            <el-descriptions-item label="未审核排除">{{ preview.excluded.not_approved }}</el-descriptions-item>
            <el-descriptions-item label="冲突排除">{{ preview.excluded.conflict }}</el-descriptions-item>
            <el-descriptions-item label="校验失败排除">
              {{ preview.excluded.validation_failed }}
            </el-descriptions-item>
            <el-descriptions-item label="负样本缺工具排除">
              {{ preview.excluded.negative_without_reject_tool }}
            </el-descriptions-item>
          </el-descriptions>
          <div v-if="preview.exportable_count > 0" class="dist-row">
            <div class="dist-block">
              <div class="dist-title">Tool 分布（前 15）</div>
              <el-tag v-for="item in topTools" :key="item.name" class="dist-tag">
                {{ item.name }} × {{ item.count }}
              </el-tag>
            </div>
            <div class="dist-block">
              <div class="dist-title">语言分布</div>
              <el-tag v-for="item in languageDist" :key="item.name" class="dist-tag">
                {{ item.label }} × {{ item.count }}
              </el-tag>
            </div>
          </div>
        </template>
        <el-empty v-else description="选择项目后显示预览" />
      </el-card>

      <el-alert
        v-if="lastExport"
        type="success"
        :closable="false"
        show-icon
        class="block"
        :title="`导出完成：训练 ${lastExport.manifest.counts.train} / 验证 ${lastExport.manifest.counts.validation} / 测试 ${lastExport.manifest.counts.test} 条（${lastExport.format} 格式）`"
      >
        <div v-for="w in lastExport.manifest.warnings" :key="w" class="hint">{{ w }}</div>
        <el-button type="primary" size="small" @click="download(lastExport)">
          下载 {{ lastExport.output_path }}
        </el-button>
      </el-alert>

      <el-card shadow="never" class="block">
        <template #header>导出历史</template>
        <el-table v-loading="historyLoading" :data="history">
          <el-table-column label="时间" width="170">
            <template #default="{ row }">{{ formatTime(row.created_at) }}</template>
          </el-table-column>
          <el-table-column prop="version" label="数据版本" min-width="180" />
          <el-table-column label="格式" width="140">
            <template #default="{ row }">
              <el-tag :type="row.format === 'functiongemma' ? 'success' : 'info'">
                {{ row.format === 'functiongemma' ? 'FunctionGemma' : 'OpenAI' }}
              </el-tag>
            </template>
          </el-table-column>
          <el-table-column label="数量（训练/验证/测试）" width="200">
            <template #default="{ row }">
              {{ row.manifest.counts.train }} / {{ row.manifest.counts.validation }} /
              {{ row.manifest.counts.test }}
            </template>
          </el-table-column>
          <el-table-column label="种子" width="90">
            <template #default="{ row }">{{ row.split_config.seed }}</template>
          </el-table-column>
          <el-table-column label="Tools 范围" width="120">
            <template #default="{ row }">
              {{ row.split_config.tool_scope === 'all' ? '全部' : row.split_config.tool_scope === 'hard' ? '易混淆约10个' : '目标+control' }}
            </template>
          </el-table-column>
          <el-table-column label="操作" width="100" fixed="right">
            <template #default="{ row }">
              <el-button link type="primary" @click="download(row)">下载 zip</el-button>
            </template>
          </el-table-column>
        </el-table>
        <el-empty v-if="!historyLoading && history.length === 0" description="暂无导出记录" />
        <el-pagination
          v-if="historyTotal > historyPageSize"
          class="pager"
          layout="prev, pager, next, total"
          :total="historyTotal"
          :page-size="historyPageSize"
          :current-page="historyPage"
          @current-change="onHistoryPage"
        />
      </el-card>
    </template>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import {
  api,
  ApiError,
  formatTime,
  languageLabels,
  type ExportFormat,
  type ExportPreview,
  type ExportRecord,
  type Project,
} from '@/api/client'
import ProjectPicker from '@/components/ProjectPicker.vue'

const projectId = ref<number | null>(null)
const projects = ref<Project[]>([])
const projectsLoaded = ref(false)
const error = ref('')

const format = ref<ExportFormat>('functiongemma')
const ratioTrain = ref(80)
const ratioValidation = ref(10)
const ratioTest = ref(10)
const seed = ref(42)
const toolScope = ref<'all' | 'relevant' | 'hard'>('hard')

const preview = ref<ExportPreview | null>(null)
const previewLoading = ref(false)
const exporting = ref(false)
const lastExport = ref<ExportRecord | null>(null)

const history = ref<ExportRecord[]>([])
const historyLoading = ref(false)
const historyPage = ref(1)
const historyPageSize = 10
const historyTotal = ref(0)

const topTools = computed(() => {
  if (!preview.value) return []
  return Object.entries(preview.value.tool_distribution)
    .map(([name, count]) => ({ name, count }))
    .sort((a, b) => b.count - a.count)
    .slice(0, 15)
})

const languageDist = computed(() => {
  if (!preview.value) return []
  return Object.entries(preview.value.language_distribution)
    .map(([name, count]) => ({ name, label: languageLabels[name] ?? name, count }))
    .sort((a, b) => b.count - a.count)
})

function onProjectsLoaded(list: Project[]) {
  projects.value = list
  projectsLoaded.value = true
}

async function loadPreview() {
  if (!projectId.value) {
    preview.value = null
    return
  }
  previewLoading.value = true
  error.value = ''
  try {
    preview.value = await api.previewExport(projectId.value, format.value)
  } catch (e) {
    error.value = e instanceof ApiError ? e.displayText() : '加载导出预览失败'
  } finally {
    previewLoading.value = false
  }
}

async function loadHistory() {
  if (!projectId.value) {
    history.value = []
    historyTotal.value = 0
    return
  }
  historyLoading.value = true
  try {
    const data = await api.listExports(projectId.value, historyPage.value, historyPageSize)
    history.value = data.items
    historyTotal.value = data.total
  } catch (e) {
    error.value = e instanceof ApiError ? e.displayText() : '加载导出历史失败'
  } finally {
    historyLoading.value = false
  }
}

function onHistoryPage(page: number) {
  historyPage.value = page
  loadHistory()
}

async function doExport() {
  if (!projectId.value) return
  if (ratioTrain.value + ratioValidation.value + ratioTest.value <= 0) {
    ElMessage.warning('划分比例之和必须大于 0')
    return
  }
  exporting.value = true
  error.value = ''
  try {
    lastExport.value = await api.createExport(projectId.value, {
      format: format.value,
      ratios: { train: ratioTrain.value, validation: ratioValidation.value, test: ratioTest.value },
      seed: seed.value,
      tool_scope: toolScope.value,
    })
    ElMessage.success('数据集导出完成')
    historyPage.value = 1
    await Promise.all([loadPreview(), loadHistory()])
  } catch (e) {
    error.value = e instanceof ApiError ? e.displayText() : '导出失败'
  } finally {
    exporting.value = false
  }
}

function download(record: ExportRecord) {
  const a = document.createElement('a')
  a.href = api.exportDownloadUrl(record.id)
  a.download = record.output_path
  a.click()
}

watch(projectId, () => {
  lastExport.value = null
  historyPage.value = 1
  loadPreview()
  loadHistory()
})
watch(format, loadPreview)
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
.hint {
  color: #909399;
  font-size: 13px;
  margin-left: 8px;
}
.ratio-label {
  margin: 0 8px 0 4px;
  color: #606266;
}
.dist-row {
  display: flex;
  gap: 32px;
  margin-top: 16px;
  flex-wrap: wrap;
}
.dist-title {
  font-weight: 600;
  margin-bottom: 8px;
}
.dist-tag {
  margin: 0 6px 6px 0;
}
.pager {
  margin-top: 12px;
  justify-content: flex-end;
}
</style>
