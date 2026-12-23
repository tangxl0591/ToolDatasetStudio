<template>
  <el-dialog
    :model-value="visible"
    :title="sample ? '编辑样本' : '手动新建样本'"
    width="680px"
    @update:model-value="$emit('update:visible', $event)"
    @open="initForm"
  >
    <el-alert v-if="error" type="error" :title="error" show-icon :closable="false" class="block" />
    <el-form label-width="110px">
      <el-form-item label="样本类型">
        <el-select v-model="form.sample_type" style="width: 220px">
          <el-option
            v-for="(label, value) in sampleTypeLabels"
            :key="value"
            :label="label"
            :value="value"
          />
        </el-select>
        <span v-if="form.sample_type === 'negative'" class="hint">
          负样本不调用 Tool，只保存用户文本与 assistant 文本回复；导出格式待 Notebook 确认。
        </span>
      </el-form-item>
      <el-form-item v-if="form.sample_type !== 'negative'" label="目标 Tool">
        <el-select v-model="form.tool_id" placeholder="选择 Tool" filterable style="width: 100%">
          <el-option
            v-for="tool in tools"
            :key="tool.id"
            :label="`${tool.name}（${tool.category}）`"
            :value="tool.id"
          />
        </el-select>
      </el-form-item>
      <el-form-item label="用户输入">
        <el-input v-model="form.user_text" type="textarea" :rows="3" placeholder="例如：帮我打开 Wi-Fi" />
      </el-form-item>
      <el-form-item v-if="form.sample_type !== 'negative'" label="参数 JSON">
        <el-input
          v-model="argumentsText"
          type="textarea"
          :rows="6"
          class="mono"
          placeholder='{"enabled": true}'
        />
        <div class="hint">参数必须是 JSON 对象；保存后服务端会按 Tool Schema 校验，失败样本会保存为草稿供修正。</div>
      </el-form-item>
      <el-form-item v-else label="Assistant 回复">
        <el-input
          v-model="form.assistant_text"
          type="textarea"
          :rows="3"
          placeholder="例如：抱歉，我无法完成这个请求，只能控制设备功能。"
        />
      </el-form-item>
      <el-form-item label="语言">
        <el-radio-group v-model="form.language">
          <el-radio-button value="zh">中文</el-radio-button>
          <el-radio-button value="en">英文</el-radio-button>
          <el-radio-button value="mixed">中英混合</el-radio-button>
        </el-radio-group>
      </el-form-item>
    </el-form>
    <template #footer>
      <el-button @click="$emit('update:visible', false)">取消</el-button>
      <el-button type="primary" :loading="saving" @click="save">保存并校验</el-button>
    </template>
  </el-dialog>
</template>

<script setup lang="ts">
import { reactive, ref } from 'vue'
import { ElMessage } from 'element-plus'
import {
  api,
  ApiError,
  sampleTypeLabels,
  type Sample,
  type SampleInput,
  type Tool,
} from '@/api/client'

const props = defineProps<{
  visible: boolean
  projectId: number
  tools: Tool[]
  sample: Sample | null
}>()
const emit = defineEmits<{
  'update:visible': [value: boolean]
  saved: []
}>()

const form = reactive({
  tool_id: null as number | null,
  user_text: '',
  assistant_text: '',
  language: 'zh',
  sample_type: 'standard',
})
const argumentsText = ref('{}')
const saving = ref(false)
const error = ref('')

function initForm() {
  error.value = ''
  if (props.sample) {
    form.tool_id = props.sample.tool_id
    form.user_text = props.sample.user_text
    form.assistant_text = props.sample.assistant_text
    form.language = props.sample.language
    form.sample_type = props.sample.sample_type
    argumentsText.value = JSON.stringify(props.sample.arguments ?? {}, null, 2)
  } else {
    form.tool_id = props.tools[0]?.id ?? null
    form.user_text = ''
    form.assistant_text = ''
    form.language = 'zh'
    form.sample_type = 'standard'
    argumentsText.value = '{}'
  }
}

async function save() {
  error.value = ''
  let args: Record<string, unknown> = {}
  if (form.sample_type !== 'negative') {
    try {
      const parsed = JSON.parse(argumentsText.value || '{}') as unknown
      if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
        error.value = '参数 JSON 必须是对象，例如 {"enabled": true}'
        return
      }
      args = parsed as Record<string, unknown>
    } catch (e) {
      error.value = '参数 JSON 不合法：' + (e instanceof Error ? e.message : String(e))
      return
    }
  }
  const input: SampleInput = {
    tool_id: form.sample_type === 'negative' ? null : form.tool_id,
    user_text: form.user_text,
    arguments: args,
    assistant_text: form.assistant_text,
    language: form.language,
    sample_type: form.sample_type,
  }
  saving.value = true
  try {
    const saved = props.sample
      ? await api.updateSample(props.sample.id, input)
      : await api.createSample(props.projectId, input)
    if (saved.validation.valid) {
      ElMessage.success('样本已保存，校验通过，等待审核')
    } else {
      ElMessage.warning('样本已保存为草稿，但校验未通过，请查看校验结果修正')
    }
    emit('update:visible', false)
    emit('saved')
  } catch (e) {
    error.value = e instanceof ApiError ? e.displayText() : '保存失败'
  } finally {
    saving.value = false
  }
}
</script>

<style scoped>
.block {
  margin-bottom: 16px;
}
.hint {
  color: #909399;
  font-size: 12px;
  margin-left: 10px;
  line-height: 1.5;
}
.mono :deep(textarea) {
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
}
</style>
