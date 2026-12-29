<template>
  <div>
    <div class="toolbar">
      <h2 class="page-title">设置</h2>
    </div>

    <el-alert v-if="error" type="error" :title="error" show-icon :closable="false" class="block" />

    <el-card shadow="never" class="block">
      <template #header>AI 生成服务（OpenAI 兼容接口）</template>
      <el-form label-width="140px" class="settings-form">
        <el-form-item label="服务商显示名">
          <el-input v-model="form.provider" placeholder="如 DeepSeek / cc-switch 本地代理（仅用于显示）" />
        </el-form-item>
        <el-form-item label="Base URL">
          <el-input v-model="form.base_url" placeholder="https://api.deepseek.com" />
          <div class="hint">
            DeepSeek 官方示例：<code>https://api.deepseek.com</code>；
            cc-switch 等本地代理示例：<code>http://127.0.0.1:15721/v1</code>（端口以 cc-switch 界面显示为准）。
            末尾斜杠可有可无，不要填到 <code>/chat/completions</code>。
          </div>
        </el-form-item>
        <el-form-item label="模型名">
          <el-input v-model="form.model" placeholder="如 deepseek-flash，或 cc-switch 中配置的模型名" />
          <div class="hint">须与服务实际提供的模型一致；旧模型名 deepseek-chat 已停用，请填账户或代理里实际显示的模型名。</div>
        </el-form-item>
        <el-form-item label="API Key">
          <el-input
            v-model="form.api_key"
            type="password"
            show-password
            autocomplete="off"
            :placeholder="keyPlaceholder"
          />
          <div class="hint">
            Key 只保存在本机数据库中，不发给浏览器明文、不写入样本/导出/日志。
            本地代理不需要 Key 时可留空；已保存的 Key 留空表示不修改。
            <el-button v-if="saved?.has_api_key" link type="danger" size="small" @click="clearKey">
              清除已保存的 Key
            </el-button>
          </div>
        </el-form-item>
        <el-form-item label="超时（秒）">
          <el-input-number v-model="form.timeout_seconds" :min="5" :max="600" />
          <span class="hint">单次请求超时；本地代理或大批量时可适当调大。</span>
        </el-form-item>
        <el-form-item label="并发数">
          <el-input-number v-model="form.concurrency" :min="1" :max="16" />
          <span class="hint">同时发起的批次请求数；官方接口注意额度与限流，本地代理看机器性能。</span>
        </el-form-item>
        <el-form-item>
          <el-button type="primary" :loading="saving" @click="save">保存设置</el-button>
          <el-button :loading="testing" @click="test">测试连接</el-button>
          <el-button :loading="capabilityTesting" :disabled="!form.base_url || !form.model" @click="capabilityTest">
            模型能力测试
          </el-button>
          <el-tag v-if="saved?.configured" type="success" class="status-tag">已配置</el-tag>
          <el-tag v-else type="info" class="status-tag">未配置</el-tag>
          <div class="hint">
            模型能力测试：用内置示例跑 30 条探针（中文/英文/中英混合各一批，串行），
            测单批耗时、JSON 与语言遵从，给出是否够用及并发/超时建议；慢模型约 1–3 分钟，探针样本不入库。
          </div>
        </el-form-item>
      </el-form>

      <el-alert
        v-if="testResult"
        :type="testResult.success ? 'success' : 'error'"
        show-icon
        :closable="false"
        class="block-top"
      >
        <template #title>
          {{ testResult.message }}
          <span v-if="testResult.success && testResult.reply">模型回复：「{{ testResult.reply }}」</span>
          <span v-if="testResult.latency_ms !== undefined">（耗时 {{ testResult.latency_ms }} ms）</span>
        </template>
      </el-alert>

      <el-card v-if="capability" shadow="never" class="block-top capability">
        <template #header>
          模型能力测试报告（{{ capability.model }}）
          <el-tag :type="verdictTagType" class="status-tag">{{ capability.verdict }}</el-tag>
        </template>
        <div class="capability-summary">
          平均批耗时 {{ seconds(capability.avg_batch_ms) }}，最慢批 {{ seconds(capability.max_batch_ms) }}；
          JSON 解析成功率 {{ percent(capability.parse_success_rate) }}；
          语言遵从率 {{ percent(capability.language_rate) }}。
          建议并发 {{ capability.concurrency_label }}、超时 {{ capability.recommended_timeout_seconds }} 秒。
          <el-button link type="primary" size="small" @click="applyCapabilityAdvice">填入建议值</el-button>
        </div>
        <el-table :data="capability.batches" size="small" class="block-top">
          <el-table-column prop="language_label" label="语言" width="90" />
          <el-table-column label="耗时" width="90">
            <template #default="{ row }">{{ seconds(row.duration_ms) }}</template>
          </el-table-column>
          <el-table-column label="JSON 解析" width="100">
            <template #default="{ row }">{{ row.parse_ok ? '成功' : '失败' }}</template>
          </el-table-column>
          <el-table-column label="返回条数" width="90">
            <template #default="{ row }">{{ row.returned }} / {{ row.expected }}</template>
          </el-table-column>
          <el-table-column label="语言遵从" width="110">
            <template #default="{ row }">{{ row.language_pass }} / {{ row.expected }}</template>
          </el-table-column>
          <el-table-column prop="error" label="错误" show-overflow-tooltip />
        </el-table>
        <div v-if="capability.examples.length" class="block-top">
          <div class="capability-examples-title">示例说法</div>
          <ul class="capability-examples">
            <li v-for="(ex, i) in capability.examples" :key="i">
              <el-tag size="small" type="info">{{ languageLabel(ex.language) }}</el-tag>
              {{ ex.text }}
            </li>
          </ul>
        </div>
        <ul v-if="capability.notes.length" class="capability-notes">
          <li v-for="(note, i) in capability.notes" :key="i">{{ note }}</li>
        </ul>
      </el-card>
    </el-card>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { ElMessage } from 'element-plus'
import { api, ApiError, type AISettings, type AITestResult, type AICapabilityReport } from '@/api/client'

const saved = ref<AISettings | null>(null)
const form = ref({
  provider: '',
  base_url: '',
  model: '',
  api_key: '',
  timeout_seconds: 60,
  concurrency: 3,
})
const error = ref('')
const saving = ref(false)
const testing = ref(false)
const testResult = ref<AITestResult | null>(null)
const capabilityTesting = ref(false)
const capability = ref<AICapabilityReport | null>(null)

const verdictTagType = computed(() => {
  if (capability.value?.verdict === '够用') return 'success'
  if (capability.value?.verdict === '勉强') return 'warning'
  return 'danger'
})

function seconds(ms: number) {
  return ms >= 1000 ? `${(ms / 1000).toFixed(1)} 秒` : `${ms} ms`
}
function percent(rate: number) {
  return `${Math.round(rate * 100)}%`
}
function languageLabel(lang: string) {
  return lang === 'en' ? '英文' : lang === 'mixed' ? '中英混合' : '中文'
}

const keyPlaceholder = computed(() => {
  if (saved.value?.has_api_key) {
    return `已保存（${saved.value.api_key_masked}），留空不修改，填新值则替换`
  }
  return '官方接口必填；本地代理不需要时留空'
})

function applySaved(settings: AISettings) {
  saved.value = settings
  form.value = {
    provider: settings.provider,
    base_url: settings.base_url,
    model: settings.model,
    api_key: '',
    timeout_seconds: settings.timeout_seconds,
    concurrency: settings.concurrency,
  }
}

async function load() {
  try {
    applySaved(await api.getAISettings())
  } catch (e) {
    error.value = e instanceof Error ? e.message : '加载设置失败'
  }
}

async function save() {
  error.value = ''
  saving.value = true
  try {
    applySaved(await api.updateAISettings({ ...form.value }))
    ElMessage.success('AI 设置已保存到本机')
  } catch (e) {
    error.value = e instanceof ApiError ? e.displayText() : '保存失败'
  } finally {
    saving.value = false
  }
}

async function clearKey() {
  error.value = ''
  saving.value = true
  try {
    applySaved(await api.updateAISettings({ ...form.value, api_key: '', clear_api_key: true }))
    ElMessage.success('已清除保存的 API Key')
  } catch (e) {
    error.value = e instanceof ApiError ? e.displayText() : '清除失败'
  } finally {
    saving.value = false
  }
}

async function test() {
  error.value = ''
  testResult.value = null
  testing.value = true
  try {
    testResult.value = await api.testAISettings({ ...form.value })
  } catch (e) {
    testResult.value = {
      success: false,
      message: e instanceof ApiError ? e.displayText() : '测试连接失败',
    }
  } finally {
    testing.value = false
  }
}

async function capabilityTest() {
  error.value = ''
  capability.value = null
  capabilityTesting.value = true
  try {
    capability.value = await api.capabilityTestAISettings({ ...form.value })
  } catch (e) {
    error.value = e instanceof ApiError ? e.displayText() : '模型能力测试失败'
  } finally {
    capabilityTesting.value = false
  }
}

function applyCapabilityAdvice() {
  if (!capability.value) return
  form.value.concurrency = capability.value.recommended_concurrency
  form.value.timeout_seconds = capability.value.recommended_timeout_seconds
  ElMessage.success('已填入建议并发与超时，点「保存设置」生效')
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
.block {
  margin-bottom: 16px;
}
.block-top {
  margin-top: 16px;
}
.settings-form {
  max-width: 760px;
}
.hint {
  color: #909399;
  font-size: 12px;
  line-height: 1.7;
  margin-top: 4px;
}
.hint code {
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  background: #f4f4f5;
  padding: 0 4px;
  border-radius: 3px;
}
.status-tag {
  margin-left: 12px;
}
.capability-summary {
  line-height: 1.8;
}
.capability-examples-title {
  font-weight: 600;
  margin-bottom: 6px;
}
.capability-examples,
.capability-notes {
  margin: 0;
  padding-left: 18px;
  line-height: 1.9;
}
.capability-notes {
  margin-top: 10px;
  color: #606266;
}
</style>
