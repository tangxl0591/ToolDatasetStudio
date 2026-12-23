<template>
  <el-select
    :model-value="modelValue"
    placeholder="选择项目"
    style="width: 260px"
    :disabled="projects.length === 0"
    @update:model-value="onChange"
  >
    <el-option v-for="p in projects" :key="p.id" :label="p.name" :value="p.id" />
  </el-select>
</template>

<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { useRoute } from 'vue-router'
import { api, type Project } from '@/api/client'

const props = defineProps<{ modelValue: number | null }>()
const emit = defineEmits<{
  'update:modelValue': [value: number | null]
  loaded: [projects: Project[]]
}>()

const route = useRoute()
const projects = ref<Project[]>([])

function onChange(id: number) {
  localStorage.setItem('tds:lastProjectId', String(id))
  emit('update:modelValue', id)
}

onMounted(async () => {
  const list = await api.listProjects(1, 100)
  projects.value = list.items
  emit('loaded', projects.value)
  const queryId = Number(route.query.projectId)
  const savedId = Number(localStorage.getItem('tds:lastProjectId'))
  const exists = (id: number) => projects.value.some((p) => p.id === id)
  const initial = exists(props.modelValue ?? 0)
    ? props.modelValue
    : exists(queryId)
      ? queryId
      : exists(savedId)
        ? savedId
        : (projects.value[0]?.id ?? null)
  if (initial !== props.modelValue) emit('update:modelValue', initial)
})
</script>
