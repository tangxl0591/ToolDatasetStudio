<template>
  <el-dialog
    :model-value="visible"
    :title="tool ? `编辑 Tool：${tool.name}` : '新建 Tool'"
    width="820px"
    top="5vh"
    @update:model-value="$emit('update:visible', $event)"
    @open="init"
  >
    <el-alert v-if="saveError" type="error" :title="saveError" show-icon :closable="false" class="block" />

    <el-form label-width="90px">
      <el-row :gutter="16">
        <el-col :span="12">
          <el-form-item label="名称" required>
            <el-input v-model="name" placeholder="例如：set_wifi" maxlength="64" />
          </el-form-item>
        </el-col>
        <el-col :span="12">
          <el-form-item label="类别">
            <el-select
              v-model="category"
              filterable
              allow-create
              default-first-option
              placeholder="选择或输入类别"
              style="width: 100%"
            >
              <el-option v-for="c in categoryOptions" :key="c" :label="c" :value="c" />
            </el-select>
          </el-form-item>
        </el-col>
      </el-row>
      <el-form-item label="描述" required>
        <el-input
          v-model="description"
          type="textarea"
          :rows="2"
          placeholder="模型靠描述判断何时调用，例如：Enable or disable Wi-Fi."
          maxlength="1000"
          show-word-limit
        />
      </el-form-item>
    </el-form>

    <el-tabs v-model="mode" @tab-change="onTabChange">
      <el-tab-pane label="表单编辑" name="form">
        <el-alert
          v-if="formUnsupported"
          type="warning"
          :title="`当前 Schema 含表单模式无法表示的结构（${formUnsupported}），请使用 JSON 编辑模式修改参数。名称、类别、描述仍可在此修改。`"
          show-icon
          :closable="false"
          class="block"
        />
        <template v-else>
          <el-table :data="paramRows" empty-text="暂无参数（无参数的 Tool 可直接保存）" size="small">
            <el-table-column label="参数名" min-width="150">
              <template #default="{ row }">
                <el-input v-model="row.name" placeholder="enabled" size="small" />
              </template>
            </el-table-column>
            <el-table-column label="类型" width="130">
              <template #default="{ row }">
                <el-select v-model="row.type" size="small" style="width: 100%">
                  <el-option v-for="t in paramTypes" :key="t" :label="t" :value="t" />
                </el-select>
              </template>
            </el-table-column>
            <el-table-column label="必填" width="70" align="center">
              <template #default="{ row }">
                <el-switch v-model="row.required" size="small" />
              </template>
            </el-table-column>
            <el-table-column label="描述" min-width="180">
              <template #default="{ row }">
                <el-input v-model="row.description" placeholder="参数说明" size="small" />
              </template>
            </el-table-column>
            <el-table-column label="枚举值（逗号分隔，可选）" min-width="170">
              <template #default="{ row }">
                <el-input v-model="row.enumText" placeholder="on, off" size="small" />
              </template>
            </el-table-column>
            <el-table-column label="" width="50">
              <template #default="{ $index }">
                <el-button link type="danger" @click="paramRows.splice($index, 1)">删除</el-button>
              </template>
            </el-table-column>
          </el-table>
          <div class="form-actions">
            <el-button size="small" @click="addParam">+ 添加参数</el-button>
            <el-checkbox v-model="additionalProperties">允许额外参数（additionalProperties）</el-checkbox>
          </div>
          <p class="hint">
            枚举值含逗号、或需要 minimum / pattern / 嵌套对象等高级约束时，请切换到 JSON
            编辑模式；两种模式的数据互通，切换不会丢失已填内容（表单无法表示的结构除外，届时会明确提示）。
          </p>
        </template>
      </el-tab-pane>

      <el-tab-pane label="JSON 编辑" name="json">
        <div class="json-toolbar">
          <span class="hint">编辑 parameters 的 JSON Schema，保存时服务端会做完整校验。</span>
          <el-button size="small" @click="formatJson">格式化</el-button>
        </div>
        <el-input
          v-model="jsonText"
          type="textarea"
          :rows="16"
          class="json-editor"
          spellcheck="false"
          @input="validateJsonText"
        />
        <el-alert v-if="jsonError" type="error" :title="jsonError" show-icon :closable="false" class="block-top" />
      </el-tab-pane>
    </el-tabs>

    <template #footer>
      <el-button @click="$emit('update:visible', false)">取消</el-button>
      <el-button type="primary" :loading="saving" @click="save">保存</el-button>
    </template>
  </el-dialog>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { ElMessage } from 'element-plus'
import { api, ApiError, type Tool, type ToolInput } from '@/api/client'

const props = defineProps<{
  visible: boolean
  projectId: number
  tool: Tool | null
  categories: string[]
}>()
const emit = defineEmits<{
  'update:visible': [boolean]
  saved: []
}>()

const paramTypes = ['string', 'number', 'integer', 'boolean', 'array', 'object']
const presetCategories = ['Wi-Fi', 'Bluetooth', 'Scanner', 'System', 'Battery', '未分类']
const categoryOptions = computed(() => [...new Set([...props.categories, ...presetCategories])])

interface ParamRow {
  name: string
  type: string
  required: boolean
  description: string
  enumText: string
  /** 表单不编辑但需原样保留的参数 Schema 字段（minimum、pattern、items 等）。 */
  extra: Record<string, unknown>
}

const name = ref('')
const category = ref('未分类')
const description = ref('')
const mode = ref<'form' | 'json'>('form')
const paramRows = ref<ParamRow[]>([])
const additionalProperties = ref(false)
const extraSchemaKeys = ref<Record<string, unknown>>({})
const formUnsupported = ref('')
const jsonText = ref('')
const jsonError = ref('')
const saveError = ref('')
const saving = ref(false)

function init() {
  saveError.value = ''
  jsonError.value = ''
  mode.value = 'form'
  if (props.tool) {
    name.value = props.tool.name
    category.value = props.tool.category || '未分类'
    description.value = props.tool.description
    schemaToForm(props.tool.parameters)
    jsonText.value = JSON.stringify(props.tool.parameters, null, 2)
  } else {
    name.value = ''
    category.value = '未分类'
    description.value = ''
    paramRows.value = []
    additionalProperties.value = false
    extraSchemaKeys.value = {}
    formUnsupported.value = ''
    jsonText.value = JSON.stringify({ type: 'object', properties: {}, additionalProperties: false }, null, 2)
  }
}

function addParam() {
  paramRows.value.push({ name: '', type: 'string', required: true, description: '', enumText: '', extra: {} })
}

/** 把 parameters Schema 拆进表单；遇到表单无法表示的结构时标记 formUnsupported。 */
function schemaToForm(schema: Record<string, unknown>) {
  formUnsupported.value = ''
  extraSchemaKeys.value = {}
  paramRows.value = []
  additionalProperties.value = false

  for (const [key, value] of Object.entries(schema)) {
    if (!['type', 'properties', 'required', 'additionalProperties'].includes(key)) {
      extraSchemaKeys.value[key] = value
    }
  }
  if (schema.additionalProperties === true) {
    additionalProperties.value = true
  } else if (
    schema.additionalProperties !== undefined &&
    schema.additionalProperties !== false
  ) {
    formUnsupported.value = 'additionalProperties 为 Schema 对象'
    return
  }

  const propsObj = (schema.properties ?? {}) as Record<string, unknown>
  if (typeof propsObj !== 'object' || propsObj === null || Array.isArray(propsObj)) {
    formUnsupported.value = 'properties 不是对象'
    return
  }
  const requiredList = Array.isArray(schema.required) ? (schema.required as string[]) : []

  for (const [paramName, rawProp] of Object.entries(propsObj)) {
    if (typeof rawProp !== 'object' || rawProp === null || Array.isArray(rawProp)) {
      formUnsupported.value = `参数 ${paramName} 的 Schema 不是对象`
      return
    }
    const prop = rawProp as Record<string, unknown>
    if (['properties', 'anyOf', 'oneOf', 'allOf', '$ref', 'not'].some((k) => k in prop)) {
      formUnsupported.value = `参数 ${paramName} 含嵌套/组合结构`
      return
    }
    const type = typeof prop.type === 'string' ? prop.type : ''
    if (!paramTypes.includes(type)) {
      formUnsupported.value = `参数 ${paramName} 的 type 为 ${JSON.stringify(prop.type)}`
      return
    }
    let enumText = ''
    if (prop.enum !== undefined) {
      if (!Array.isArray(prop.enum) || prop.enum.some((v) => typeof v === 'object')) {
        formUnsupported.value = `参数 ${paramName} 的 enum 不是标量数组`
        return
      }
      enumText = prop.enum.map(String).join(', ')
    }
    const extra: Record<string, unknown> = {}
    for (const [k, v] of Object.entries(prop)) {
      if (!['type', 'description', 'enum'].includes(k)) extra[k] = v
    }
    paramRows.value.push({
      name: paramName,
      type,
      required: requiredList.includes(paramName),
      description: typeof prop.description === 'string' ? prop.description : '',
      enumText,
      extra,
    })
  }
}

/** 把表单组装回 parameters Schema。返回错误字符串（空表示成功）。 */
function formToSchema(): { schema?: Record<string, unknown>; error?: string } {
  const properties: Record<string, unknown> = {}
  const required: string[] = []
  const seen = new Set<string>()
  for (const row of paramRows.value) {
    const paramName = row.name.trim()
    if (!paramName) return { error: '存在未填写名称的参数行，请填写或删除该行' }
    if (!/^[A-Za-z_][A-Za-z0-9_]*$/.test(paramName)) {
      return { error: `参数名「${paramName}」不合法：应以字母或下划线开头，只含字母、数字、下划线` }
    }
    if (seen.has(paramName)) return { error: `参数名「${paramName}」重复` }
    seen.add(paramName)

    const prop: Record<string, unknown> = { ...row.extra, type: row.type }
    if (row.description.trim()) prop.description = row.description.trim()
    const enumText = row.enumText.trim()
    if (enumText) {
      const parts = enumText.split(',').map((s) => s.trim()).filter(Boolean)
      if (row.type === 'integer' || row.type === 'number') {
        const nums = parts.map(Number)
        if (nums.some((n) => Number.isNaN(n))) {
          return { error: `参数「${paramName}」的枚举值应为数字，当前填写：${enumText}` }
        }
        prop.enum = nums
      } else if (row.type === 'boolean') {
        const bools = parts.map((p) => (p === 'true' ? true : p === 'false' ? false : null))
        if (bools.some((b) => b === null)) {
          return { error: `参数「${paramName}」的枚举值应为 true/false` }
        }
        prop.enum = bools
      } else {
        prop.enum = parts
      }
    }
    properties[paramName] = prop
    if (row.required) required.push(paramName)
  }
  const schema: Record<string, unknown> = {
    ...extraSchemaKeys.value,
    type: 'object',
    properties,
    additionalProperties: additionalProperties.value,
  }
  if (required.length > 0) schema.required = required
  return { schema }
}

function onTabChange(next: string | number) {
  saveError.value = ''
  if (next === 'json' && !formUnsupported.value) {
    const { schema, error } = formToSchema()
    if (error) {
      saveError.value = error
      mode.value = 'form'
      return
    }
    jsonText.value = JSON.stringify(schema, null, 2)
    jsonError.value = ''
  }
  if (next === 'form') {
    const parsed = parseJsonText()
    if (!parsed) {
      mode.value = 'json'
      return
    }
    schemaToForm(parsed)
  }
}

function parseJsonText(): Record<string, unknown> | null {
  try {
    const parsed = JSON.parse(jsonText.value)
    if (typeof parsed !== 'object' || parsed === null || Array.isArray(parsed)) {
      jsonError.value = 'parameters 必须是 JSON 对象'
      return null
    }
    jsonError.value = ''
    return parsed as Record<string, unknown>
  } catch (e) {
    jsonError.value = 'JSON 语法错误：' + (e instanceof Error ? e.message : String(e))
    return null
  }
}

function validateJsonText() {
  if (jsonText.value.trim()) parseJsonText()
  else jsonError.value = ''
}

function formatJson() {
  const parsed = parseJsonText()
  if (parsed) jsonText.value = JSON.stringify(parsed, null, 2)
}

async function save() {
  saveError.value = ''
  if (!name.value.trim()) {
    saveError.value = 'Tool 名称不能为空'
    return
  }
  if (!/^[A-Za-z_][A-Za-z0-9_]*$/.test(name.value.trim())) {
    saveError.value = 'Tool 名称必须是合法函数标识符：以字母或下划线开头，只含字母、数字、下划线（例如 set_wifi）'
    return
  }
  if (!description.value.trim()) {
    saveError.value = 'Tool 描述不能为空（模型靠描述判断何时调用）'
    return
  }

  let parameters: Record<string, unknown>
  if (mode.value === 'json') {
    const parsed = parseJsonText()
    if (!parsed) {
      saveError.value = jsonError.value
      return
    }
    parameters = parsed
  } else {
    if (formUnsupported.value) {
      // 表单模式下参数未被编辑，沿用原 Schema（仅改名称/类别/描述）。
      parameters = props.tool ? props.tool.parameters : { type: 'object', properties: {} }
    } else {
      const { schema, error } = formToSchema()
      if (error || !schema) {
        saveError.value = error ?? '表单数据不正确'
        return
      }
      parameters = schema
    }
  }

  const input: ToolInput = {
    name: name.value.trim(),
    category: category.value.trim() || '未分类',
    description: description.value.trim(),
    parameters,
  }
  saving.value = true
  try {
    if (props.tool) {
      await api.updateTool(props.tool.id, input)
      ElMessage.success('Tool 已更新')
    } else {
      await api.createTool(props.projectId, input)
      ElMessage.success('Tool 已创建')
    }
    emit('update:visible', false)
    emit('saved')
  } catch (e) {
    saveError.value = e instanceof ApiError ? e.displayText() : '保存失败'
  } finally {
    saving.value = false
  }
}
</script>

<style scoped>
.block {
  margin-bottom: 16px;
}
.block-top {
  margin-top: 12px;
}
.form-actions {
  display: flex;
  justify-content: space-between;
  align-items: center;
  margin-top: 12px;
}
.hint {
  color: #909399;
  font-size: 12px;
  line-height: 1.6;
}
.json-toolbar {
  display: flex;
  justify-content: space-between;
  align-items: center;
  margin-bottom: 8px;
}
.json-editor :deep(textarea) {
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: 13px;
  line-height: 1.5;
}
</style>
