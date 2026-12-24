import { createRouter, createWebHistory } from 'vue-router'

// 页面：概览 / 项目 / Tools / 数据生成 / 样本管理 / 数据审核 / 数据集导出 / 设置。
// 未实现的功能不出现在导航与路由中（禁止假按钮）。
const router = createRouter({
  history: createWebHistory(),
  routes: [
    { path: '/', name: 'overview', component: () => import('@/views/OverviewView.vue') },
    { path: '/projects', name: 'projects', component: () => import('@/views/ProjectsView.vue') },
    { path: '/tools', name: 'tools', component: () => import('@/views/ToolsView.vue') },
    {
      path: '/projects/:projectId/tools',
      name: 'project-tools',
      component: () => import('@/views/ToolsView.vue'),
    },
    { path: '/generation', name: 'generation', component: () => import('@/views/GenerationView.vue') },
    { path: '/samples', name: 'samples', component: () => import('@/views/SamplesView.vue') },
    { path: '/review', name: 'review', component: () => import('@/views/ReviewView.vue') },
    { path: '/export', name: 'export', component: () => import('@/views/ExportView.vue') },
    { path: '/settings', name: 'settings', component: () => import('@/views/SettingsView.vue') },
    { path: '/:pathMatch(.*)*', redirect: '/' },
  ],
})

export default router
