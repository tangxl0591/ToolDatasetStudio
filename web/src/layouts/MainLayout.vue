<template>
  <el-container class="layout">
    <el-aside width="200px" class="aside">
      <div class="logo">ToolDatasetStudio</div>
      <el-menu :default-active="activeMenu" router class="menu">
        <el-menu-item index="/">
          <el-icon><DataBoard /></el-icon>
          <span>概览</span>
        </el-menu-item>
        <el-menu-item index="/projects">
          <el-icon><Folder /></el-icon>
          <span>项目</span>
        </el-menu-item>
        <el-menu-item index="/tools">
          <el-icon><Tools /></el-icon>
          <span>Tools</span>
        </el-menu-item>
        <el-menu-item index="/generation">
          <el-icon><MagicStick /></el-icon>
          <span>数据生成</span>
        </el-menu-item>
        <el-menu-item index="/samples">
          <el-icon><List /></el-icon>
          <span>样本管理</span>
        </el-menu-item>
        <el-menu-item index="/review">
          <el-icon><CircleCheck /></el-icon>
          <span>数据审核</span>
        </el-menu-item>
        <el-menu-item index="/export">
          <el-icon><Download /></el-icon>
          <span>数据集导出</span>
        </el-menu-item>
        <el-menu-item index="/settings">
          <el-icon><Setting /></el-icon>
          <span>设置</span>
        </el-menu-item>
      </el-menu>
      <div class="aside-footer">FunctionGemma<br />微调数据准备</div>
    </el-aside>
    <el-main class="main">
      <router-view />
    </el-main>
  </el-container>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useRoute } from 'vue-router'
import {
  CircleCheck,
  DataBoard,
  Download,
  Folder,
  List,
  MagicStick,
  Setting,
  Tools,
} from '@element-plus/icons-vue'

const route = useRoute()
const activeMenu = computed(() => {
  if (route.path === '/') return '/'
  if (route.path.startsWith('/projects/') && route.path.endsWith('/tools')) return '/tools'
  if (route.path.startsWith('/projects')) return '/projects'
  if (route.path.startsWith('/tools')) return '/tools'
  if (route.path.startsWith('/generation')) return '/generation'
  if (route.path.startsWith('/samples')) return '/samples'
  if (route.path.startsWith('/review')) return '/review'
  if (route.path.startsWith('/export')) return '/export'
  if (route.path.startsWith('/settings')) return '/settings'
  return '/'
})
</script>

<style scoped>
.layout {
  height: 100vh;
}
.aside {
  background: #1f2d3d;
  display: flex;
  flex-direction: column;
}
.logo {
  color: #fff;
  font-size: 16px;
  font-weight: 600;
  padding: 18px 20px 14px;
  letter-spacing: 0.2px;
}
.menu {
  flex: 1;
  border-right: none;
  background: transparent;
}
.menu :deep(.el-menu-item) {
  color: #c0c8d4;
}
.menu :deep(.el-menu-item:hover) {
  background: #26374a;
  color: #fff;
}
.menu :deep(.el-menu-item.is-active) {
  background: #2b4a6f;
  color: #fff;
}
.aside-footer {
  color: #7d8aa0;
  font-size: 12px;
  line-height: 1.6;
  padding: 14px 20px;
}
.main {
  padding: 20px 24px;
  overflow-y: auto;
}
</style>
