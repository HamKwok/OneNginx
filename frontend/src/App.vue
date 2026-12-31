<script setup>
import { ref, provide, onMounted, onUnmounted, computed } from 'vue'
import { get, setToken, getToken } from './api'
import { connectEvents, disconnectEvents, eventState } from './events'
import Icon from './components/Icon.vue'
import LoginView from './views/LoginView.vue'
import OverviewView from './views/OverviewView.vue'
import SitesView from './views/SitesView.vue'
import ProxiesView from './views/ProxiesView.vue'
import CertsView from './views/CertsView.vue'
import FilesView from './views/FilesView.vue'
import NotificationsView from './views/NotificationsView.vue'
import SettingsView from './views/SettingsView.vue'

const authed = ref(false)
const active = ref('overview')
const toasts = ref([])
const theme = ref(localStorage.getItem('onenginx_theme') || 'light')
const proxyDraft = ref(null)
const refreshTick = ref(0)
const booting = ref(true)

const meta = {
  overview: ['运行总览', '主机资源、站点健康与实时监控'],
  sites: ['站点管理', '管理静态页面与动态应用进程'],
  proxies: ['反向代理', '域名转发、HTTPS 与重定向规则'],
  certs: ['证书管理', '系统证书、上传证书与自动签发续期'],
  files: ['文件管理', '浏览与编辑数据目录中的文件'],
  notifications: ['消息通知', 'ClawHub 推送、远程命令与事件记录'],
  settings: ['系统设置', '端口、证书目录、图标刷新与维护工具']
}
const navGroups = [
  {
    label: '控制台',
    items: [
      { key: 'overview', label: '运行总览', icon: 'dashboard' },
      { key: 'sites', label: '站点管理', icon: 'layers' },
      { key: 'proxies', label: '反向代理', icon: 'share' }
    ]
  },
  {
    label: '资源',
    items: [
      { key: 'certs', label: '证书管理', icon: 'shield' },
      { key: 'files', label: '文件管理', icon: 'folder' }
    ]
  },
  {
    label: '系统',
    items: [
      { key: 'notifications', label: '消息通知', icon: 'bell' },
      { key: 'settings', label: '系统设置', icon: 'settings' }
    ]
  }
]
const allNavs = navGroups.flatMap(g => g.items)
const views = {
  overview: OverviewView, sites: SitesView, proxies: ProxiesView,
  certs: CertsView, files: FilesView, notifications: NotificationsView, settings: SettingsView
}
const currentMeta = computed(() => meta[active.value] || ['', ''])

function applyTheme() {
  document.documentElement.setAttribute('data-theme', theme.value)
}
function toggleTheme() {
  theme.value = theme.value === 'dark' ? 'light' : 'dark'
  localStorage.setItem('onenginx_theme', theme.value)
  applyTheme()
}
function toast(message, type = 'ok') {
  const id = Date.now() + Math.random()
  toasts.value.push({ id, message, type })
  setTimeout(() => { toasts.value = toasts.value.filter(t => t.id !== id) }, 4200)
}
function navigate(key) { active.value = key }
function doRefresh() { refreshTick.value++ }
function onLogin() {
  authed.value = true
  connectEvents(getToken())
}
function logout() {
  disconnectEvents()
  setToken('')
  authed.value = false
}
function onUnauthorized() {
  if (authed.value) {
    disconnectEvents()
    setToken('')
    authed.value = false
    toast('登录已过期，请重新登录', 'warn')
  }
}

applyTheme()
provide('toast', toast)
provide('navigate', navigate)
provide('proxyDraft', proxyDraft)
provide('refreshTick', refreshTick)
provide('theme', theme)

onMounted(async () => {
  window.addEventListener('onenginx:unauthorized', onUnauthorized)
  if (getToken()) {
    try {
      await get('/me')
      authed.value = true
      connectEvents(getToken())
    } catch {
      setToken('')
      disconnectEvents()
    }
  }
  booting.value = false
})
onUnmounted(() => {
  window.removeEventListener('onenginx:unauthorized', onUnauthorized)
  disconnectEvents()
})
</script>

<template>
  <div class="toast-wrap">
    <div v-for="t in toasts" :key="t.id" class="toast" :class="t.type">
      <Icon :name="t.type === 'err' ? 'alert' : (t.type === 'warn' ? 'info' : 'check')" :size="15" style="margin-top:2px;flex:0 0 15px" />
      <span>{{ t.message }}</span>
    </div>
  </div>

  <div v-if="booting" style="height:100vh;display:grid;place-items:center;color:var(--muted)">加载中…</div>

  <LoginView v-else-if="!authed" @logged="onLogin" />

  <div v-else class="app-shell">
    <aside class="sidebar">
      <div class="brand">
        <div class="brand-mark">N</div>
        <div>
          <div class="brand-name">OneNginx</div>
          <div class="brand-sub">Edge Console</div>
        </div>
      </div>
      <div class="nav-scroll">
        <template v-for="g in navGroups" :key="g.label">
          <div class="nav-label">{{ g.label }}</div>
          <button v-for="n in g.items" :key="n.key" class="nav-item" :class="{ active: active === n.key }" @click="active = n.key">
            <Icon :name="n.icon" /><span>{{ n.label }}</span>
            <span v-if="n.key === 'notifications' && eventState.connected" class="nav-badge">LIVE</span>
          </button>
        </template>
      </div>
      <div class="sidebar-foot">
        <div class="side-status">
          <span class="dot" :class="eventState.connected ? 'ok' : 'warn'"></span>
          <b>{{ eventState.connected ? '实时通道已连接' : '实时通道重连中' }}</b>
        </div>
        <button class="side-logout" @click="logout"><Icon name="logout" :size="15" /> 退出登录</button>
      </div>
    </aside>

    <div class="main">
      <header class="topbar">
        <div class="topbar-title">
          <h1>{{ currentMeta[0] }}</h1>
          <p>{{ currentMeta[1] }}</p>
        </div>
        <div class="topbar-actions">
          <span class="live-pill hide-mobile" :class="{ online: eventState.connected }">
            <span class="live-dot"></span>{{ eventState.connected ? '实时同步' : '连接中断' }}
          </span>
          <button class="btn-icon" title="刷新当前页面数据" @click="doRefresh"><Icon name="refresh" :size="16" /></button>
          <button class="btn-icon" :title="theme === 'dark' ? '切换浅色主题' : '切换深色主题'" @click="toggleTheme">
            <Icon :name="theme === 'dark' ? 'sun' : 'moon'" :size="16" />
          </button>
          <button class="btn-icon hide-mobile" title="退出登录" @click="logout"><Icon name="logout" :size="16" /></button>
        </div>
      </header>
      <main class="page">
        <div class="page-inner">
          <component :is="views[active]" :key="active" />
        </div>
      </main>
    </div>

    <nav class="mobile-nav">
      <button v-for="n in allNavs" :key="n.key" :class="{ active: active === n.key }" @click="active = n.key">
        <Icon :name="n.icon" :size="17" /><span>{{ n.label.slice(0, 2) }}</span>
      </button>
    </nav>
  </div>
</template>
