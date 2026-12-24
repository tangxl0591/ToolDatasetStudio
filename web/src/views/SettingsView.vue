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
          <el-input v-model="form.base_url" placeholder="https://api.deepseek.com/v1" />
          <div class="hint">
            DeepSeek 官方示例：<code>https://api.deepseek.com/v1</code>；
            cc-switch 等本地代理示例：<code>http://127.0.0.1:15721/v1</code>（端口以 cc-switch 界面显示为准）。
            末尾斜杠可有可无，不要填到 <code>/chat/completions</code>。
          </div>
        </el-form-item>
        <el-form-item label="模型名">
          <el-input v-model="form.model" placeholder="如 deepseek-chat，或 cc-switch 中配置的模型名" />
          <div class="hint">须与服务实际提供的模型一致；用推理模型（如 deepseek-reasoner）可能只返回思考内容，建议用对话模型。</div>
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
          <el-tag v-if="saved?.configured" type="success" class="status-tag">已配置</el-tag>
          <el-tag v-else type="info" class="status-tag">未配置</el-tag>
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
    </el-card>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { ElMessage } from 'element-plus'
import { api, ApiError, type AISettings, type AITestResult } from '@/api/client'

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
</style>
