import { createRouter, createWebHistory } from 'vue-router'

// 第一期仅三个页面：概览 / 项目 / Tools。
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
    { path: '/:pathMatch(.*)*', redirect: '/' },
  ],
})

export default router
