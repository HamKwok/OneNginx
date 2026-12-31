<script setup>
import { ref, computed, onMounted, onUnmounted, inject, watch } from 'vue'
import { get, put, post } from '../api'
import { onEvent } from '../events'
import { formatBytes, formatRate, pct, fmtNum, formatUptime, timeAgo, fmtTime, typeLabel, typeTag, typeIcon, isDynamicType, siteStatus, healthMeta, meterCls, progressColor, debounce } from '../utils'
import Icon from '../components/Icon.vue'
import LineChart from '../components/LineChart.vue'
import SiteDetailDrawer from '../components/SiteDetailDrawer.vue'
import SiteEditor from '../components/SiteEditor.vue'

const toast = inject('toast')
const navigate = inject('navigate')
const refreshTick = inject('refreshTick')

const data = ref({})
const loading = ref(true)
const refreshing = ref(false)
const lastLoaded = ref(Date.now())
const autoRefresh = ref(true)
const pollSec = ref(Number(localStorage.getItem('onenginx_poll_sec') ?? 5))
const detail = ref(null)
const editing = ref(null)
const saving = ref(false)
const iconBusy = ref('')
let tickTimer = null
let offEvent = null

const system = computed(() => data.value.system || {})
const history = computed(() => data.value.history || [])
const sites = computed(() => data.value.sites || [])
const visits = computed(() => data.value.visits || {})
const activity = computed(() => data.value.activity || [])
const charts = computed(() => {
  const labels = history.value.map(h => fmtTime(new Date(h.t)))
  return {
    labels,
    resource: [
      { name: 'CPU', color: '#3b82f6', values: history.value.map(h => h.cpu || 0) },
      { name: '内存', color: '#8b5cf6', values: history.value.map(h => h.mem || 0) }
    ],
    network: [
      { name: '下载', color: '#06b6d4', values: history.value.map(h => h.rx_rate || 0) },
      { name: '上传', color: '#f59e0b', values: history.value.map(h => h.tx_rate || 0) }
    ]
  }
})

const alerts = computed(() => {
  const list = []
  if (data.value.nginx_error) list.push({ cls: 'err', text: 'Nginx 配置错误：' + data.value.nginx_error })
  if (data.value.nginx_ok === false) list.push({ cls: 'err', text: 'Nginx 配置校验未通过，请前往设置检查' })
  const errSites = sites.value.filter(s => s.enabled && s.status === 'error')
  if (errSites.length) list.push({ cls: 'err', text: `有 ${errSites.length} 个站点处于异常状态：${errSites.map(s => s.name).slice(0, 4).join('、')}` })
  const down = sites.value.filter(s => s.enabled && s.health?.checked_at && !s.health.ok)
  if (down.length) list.push({ cls: 'warn', text: `健康检查异常：${down.map(s => s.name).slice(0, 4).join('、')}` })
  ;(data.value.certs_soon || []).forEach(c => {
    list.push({ cls: c.days_left <= 7 ? 'err' : 'warn', text: c.days_left <= 0 ? `证书「${c.name}」已过期` : `证书「${c.name}」将在 ${c.days_left} 天后到期` })
  })
  if (data.value.clawhub?.last_error) list.push({ cls: 'warn', text: 'ClawHub 连接异常：' + data.value.clawhub.last_error })
  return list
})

const certSoon = computed(() => data.value.certs_soon || [])

async function load(quiet = false) {
  if (!quiet) refreshing.value = true
  try {
    const res = await get('/overview')
    data.value = res
    lastLoaded.value = Date.now()
    if (detail.value) {
      const fresh = (res.sites || []).find(s => s.id === detail.value.id)
      if (fresh) detail.value = fresh
    }
  } catch (e) {
    if (!quiet) toast(e.message, 'err')
  } finally {
    loading.value = false
    refreshing.value = false
  }
}

const reloadSoon = debounce(() => load(true), 350)

function changePoll() {
  localStorage.setItem('onenginx_poll_sec', String(pollSec.value))
}

onMounted(async () => {
  await load()
  tickTimer = setInterval(() => {
    if (!autoRefresh.value || pollSec.value <= 0) return
    if (document.visibilityState !== 'visible') return
    if (Date.now() - lastLoaded.value >= pollSec.value * 1000) load(true)
  }, 1000)
  offEvent = onEvent(['sites', 'monitor', 'icons', 'activity', 'settings', 'certs', 'clawhub'], reloadSoon)
  document.addEventListener('visibilitychange', onVisible)
})
onUnmounted(() => {
  clearInterval(tickTimer)
  if (offEvent) offEvent()
  document.removeEventListener('visibilitychange', onVisible)
})
function onVisible() {
  if (document.visibilityState === 'visible') load(true)
}
watch(refreshTick, () => load())

async function quickAction(site, act) {
  try {
    await post(`/sites/${site.id}/action`, { action: act })
    toast(act === 'start' ? '已启动' : '已停止')
    await load(true)
  } catch (e) { toast(e.message, 'err') }
}
async function refreshIcon(site) {
  iconBusy.value = site.id
  try {
    await post(`/sites/${site.id}/icon/refresh`)
    toast(`已刷新「${site.name}」图标`)
    await load(true)
  } catch (e) { toast(e.message, 'err') } finally { iconBusy.value = '' }
}
function openDetail(site) { detail.value = site }
function editSite(site) { detail.value = null; editing.value = site }
async function saveSite(payload) {
  if (saving.value) return
  saving.value = true
  try {
    const res = await put('/sites/' + payload.id, payload)
    if (res.warning) toast('已保存，但配置应用存在警告：' + res.warning, 'warn')
    else toast('配置已保存并生效')
    editing.value = null
    await load(true)
  } catch (e) {
    toast(e.message, 'err')
  } finally {
    saving.value = false
  }
}
function siteCpu(site) { return site.process?.running ? site.process.cpu_percent : null }
</script>

<template>
  <div class="hero-strip" v-if="!loading">
    <div>
      <div class="hero-title">
        <Icon name="server" :size="17" /> {{ system.hostname || 'OneNginx 主机' }}
        <span class="tag" style="background:rgba(148,163,184,.16);color:#cbd5e1">{{ system.os_name && system.os_name.toLowerCase() !== (data.platform || '').toLowerCase() ? data.platform + ' · ' + system.os_name : (system.os_name || data.platform) }}</span>
      </div>
      <div class="hero-sub">
        {{ system.cpu_model || 'CPU' }} · {{ system.cpu_cores || '—' }} 核 · 已运行 {{ formatUptime(system.uptime_sec) }} · 控制台运行 {{ data.uptime }}
      </div>
    </div>
    <div class="hero-chips">
      <span class="hero-chip">IPv4 {{ data.lan_ip || '—' }}</span>
      <span v-if="data.lan_ipv6" class="hero-chip">IPv6 {{ data.lan_ipv6 }}</span>
      <span class="hero-chip" :class="data.nginx_ok ? 'ok' : 'err'">
        <Icon name="globe" :size="12" /> Nginx {{ data.nginx_ok ? '正常' : '异常' }}
      </span>
      <span class="hero-chip" :class="data.nginx_running ? 'ok' : 'warn'">网关 {{ data.http_port }} / {{ data.https_port }}</span>
    </div>
  </div>

  <div v-if="alerts.length" class="stack-sm">
    <div v-for="(a, i) in alerts.slice(0, 4)" :key="i" class="alert-banner" :class="a.cls === 'err' ? 'err' : ''">
      <Icon name="alert" :size="15" /><div>{{ a.text }}</div>
    </div>
  </div>

  <div class="row between wrap gap-8">
    <div class="row gap-12 wrap">
      <div class="row gap-6">
        <span class="dot" :class="data.nginx_ok ? 'ok' : 'err'"></span>
        <span class="small muted">数据更新于 {{ fmtTime(new Date(lastLoaded)) }}</span>
      </div>
    </div>
    <div class="row gap-8 wrap">
      <label class="switch"><input type="checkbox" v-model="autoRefresh" /><i></i>自动刷新</label>
      <select class="select input-sm" style="width:110px" v-model.number="pollSec" @change="changePoll">
        <option :value="0">手动刷新</option>
        <option :value="5">每 5 秒</option>
        <option :value="10">每 10 秒</option>
        <option :value="30">每 30 秒</option>
      </select>
      <button class="btn btn-ghost btn-sm" :disabled="refreshing" @click="load()"><Icon name="refresh" :size="14" :class="{ spin: refreshing }" /> 立即刷新</button>
    </div>
  </div>

  <!-- KPI -->
  <div class="grid cols-6 keep-2">
    <button class="card stat-card" style="text-align:left" @click="navigate('sites')">
      <div class="stat-icon blue"><Icon name="layers" /></div>
      <div class="stat-meta">
        <div class="stat-value">{{ data.sites_running ?? '—' }}<small>/ {{ data.sites_total ?? '—' }}</small></div>
        <div class="stat-label">运行中站点</div>
        <div class="stat-extra"><span>异常 {{ data.sites_error ?? 0 }}</span><span>已启用 {{ data.sites_enabled ?? 0 }}</span></div>
      </div>
    </button>
    <button class="card stat-card" style="text-align:left" @click="navigate('sites')">
      <div class="stat-icon green"><Icon name="heart" /></div>
      <div class="stat-meta">
        <div class="stat-value">{{ data.sites_healthy ?? 0 }}<small>/ {{ data.sites_enabled ?? 0 }}</small></div>
        <div class="stat-label">健康站点</div>
        <div class="stat-extra"><span>每 20 秒自动探测</span></div>
      </div>
    </button>
    <div class="card stat-card">
      <div class="stat-icon cyan"><Icon name="cpu" /></div>
      <div class="stat-meta">
        <div class="stat-value">{{ pct(system.cpu_usage) }}</div>
        <div class="stat-label">CPU 使用率 · {{ system.cpu_cores || '—' }} 核</div>
        <div class="meter" style="margin-top:6px"><i :style="{ width: pct(system.cpu_usage), background: progressColor(system.cpu_usage) }"></i></div>
        <div class="stat-extra"><span>负载 {{ Number(system.load1 || 0).toFixed(2) }}</span></div>
      </div>
    </div>
    <div class="card stat-card">
      <div class="stat-icon purple"><Icon name="memory" /></div>
      <div class="stat-meta">
        <div class="stat-value">{{ pct(system.mem_usage) }}</div>
        <div class="stat-label">内存 · {{ formatBytes(system.mem_used) }} / {{ formatBytes(system.mem_total) }}</div>
        <div class="meter" style="margin-top:6px"><i :style="{ width: pct(system.mem_usage), background: progressColor(system.mem_usage) }"></i></div>
      </div>
    </div>
    <div class="card stat-card">
      <div class="stat-icon amber"><Icon name="folder" /></div>
      <div class="stat-meta">
        <div class="stat-value">{{ pct(system.disk_usage) }}</div>
        <div class="stat-label">数据盘 · {{ formatBytes(system.disk_used) }} / {{ formatBytes(system.disk_total) }}</div>
        <div class="meter" style="margin-top:6px"><i :style="{ width: pct(system.disk_usage), background: progressColor(system.disk_usage) }"></i></div>
      </div>
    </div>
    <div class="card stat-card">
      <div class="stat-icon green"><Icon name="activity" /></div>
      <div class="stat-meta">
        <div class="stat-value">{{ fmtNum(visits.today) }}<small>今日访问</small></div>
        <div class="stat-label">累计独立访问 {{ fmtNum(visits.total) }}</div>
        <div class="stat-extra"><span>请求 {{ fmtNum(visits.requests) }}</span><span>错误 {{ visits.errors || 0 }}</span></div>
      </div>
    </div>
  </div>

  <!-- Charts -->
  <div style="display:grid;grid-template-columns:1.25fr 1fr;gap:14px" class="charts-row">
    <div class="card">
      <div class="card-head tight">
        <div>
          <div class="card-title"><Icon name="activity" :size="15" /> 资源趋势</div>
          <div class="card-desc">最近 4 分钟 CPU 与内存使用率（每 2 秒采样）</div>
        </div>
        <div class="chart-legend">
          <span><i class="legend-dot" style="background:#3b82f6"></i>CPU</span>
          <span><i class="legend-dot" style="background:#8b5cf6"></i>内存</span>
        </div>
      </div>
      <LineChart :series="charts.resource" :labels="charts.labels" :height="168" unit="%" :max="100" />
    </div>
    <div class="card">
      <div class="card-head tight">
        <div>
          <div class="card-title"><Icon name="wifi" :size="15" /> 网络吞吐</div>
          <div class="card-desc">所有网卡实时速率</div>
        </div>
        <div class="chart-legend">
          <span><i class="legend-dot" style="background:#06b6d4"></i>下载</span>
          <span><i class="legend-dot" style="background:#f59e0b"></i>上传</span>
        </div>
      </div>
      <LineChart :series="charts.network" :labels="charts.labels" :height="168" :format="formatRate" />
      <div class="row between" style="margin-top:8px">
        <div class="small muted">累计 ↓ {{ formatBytes(system.rx_bytes) }} · ↑ {{ formatBytes(system.tx_bytes) }}</div>
        <div class="small muted">{{ (system.net || []).length }} 块网卡</div>
      </div>
    </div>
  </div>

  <!-- Site monitor -->
  <div class="card flush">
    <div class="card-head tight" style="padding:16px 18px 0">
      <div>
        <div class="card-title"><Icon name="server" :size="15" /> 站点实时监控</div>
        <div class="card-desc">点击任意站点查看进程、日志、配置与详细指标</div>
      </div>
      <div class="row gap-8">
        <button class="btn btn-ghost btn-sm" @click="navigate('sites')">管理站点</button>
        <button class="btn btn-primary btn-sm" @click="navigate('sites')"><Icon name="plus" :size="14" /> 新建</button>
      </div>
    </div>
    <div v-if="!sites.length" class="empty">
      <div class="empty-icon"><Icon name="layers" :size="20" /></div>
      还没有站点，前往「站点管理」上传第一个项目
    </div>
    <div v-else class="table-wrap">
      <table class="table responsive">
        <thead>
          <tr>
            <th>站点</th>
            <th>类型</th>
            <th>状态</th>
            <th>资源占用</th>
            <th>访问</th>
            <th>健康</th>
            <th style="text-align:right">操作</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="s in sites" :key="s.id" class="clickable" @click="openDetail(s)">
            <td data-label="站点">
              <div class="cell-main">
                <span class="site-icon">
                  <Icon :name="typeIcon[s.type] || 'layers'" :size="14" />
                  <img v-if="s.icon_info?.exists" :src="s.icon_url" alt="" @error="$event.target.remove()" />
                </span>
                <div style="min-width:0">
                  <div class="truncate" style="max-width:260px">{{ s.name }}</div>
                  <div v-if="s.url" class="cell-sub truncate" style="max-width:260px">{{ s.url }}</div>
                </div>
              </div>
            </td>
            <td data-label="类型"><span class="tag" :class="typeTag[s.type]">{{ typeLabel[s.type] || s.type }}</span></td>
            <td data-label="状态">
              <span class="pill" :class="siteStatus(s).cls">{{ siteStatus(s).label }}</span>
              <div v-if="s.status_message" class="cell-sub truncate" style="max-width:180px;color:var(--danger)" :title="s.status_message">{{ s.status_message }}</div>
            </td>
            <td data-label="资源占用">
              <template v-if="isDynamicType(s.type)">
                <div class="row gap-6" style="flex-wrap:wrap">
                  <span class="tag" :class="meterCls(s.process?.cpu_percent) === 'ok' ? '' : 'warn'">CPU {{ pct(siteCpu(s) || 0) }}</span>
                  <span class="tag">内存 {{ formatBytes(s.process?.rss || 0) }}</span>
                </div>
                <div class="cell-sub">PID {{ s.process?.pid || '—' }} · 线程 {{ s.process?.threads ?? '—' }}</div>
              </template>
              <template v-else>
                <div class="small">目录 {{ formatBytes(s.disk?.bytes || 0) }}</div>
                <div class="cell-sub">由 Nginx 直接提供服务</div>
              </template>
            </td>
            <td data-label="访问">
              <div><b>{{ fmtNum(s.stats?.today || 0) }}</b> <span class="small muted">今日</span> · <span class="small muted">累计 {{ fmtNum(s.stats?.total || 0) }}</span></div>
              <div class="cell-sub">
                请求 {{ fmtNum(s.stats?.requests || 0) }}
                <span v-if="s.stats?.errors" style="color:var(--danger)"> · 错误 {{ s.stats.errors }}</span>
                <span v-if="s.stats?.avg_latency_ms"> · {{ Math.round(s.stats.avg_latency_ms) }}ms</span>
              </div>
            </td>
            <td data-label="健康">
              <span class="pill" :class="healthMeta(s).cls">{{ healthMeta(s).label }}</span>
            </td>
            <td data-label="操作">
              <div class="actions" @click.stop>
                <button class="btn-icon" :title="s.enabled ? '停止站点' : '启动站点'" @click="quickAction(s, s.enabled ? 'stop' : 'start')">
                  <Icon :name="s.enabled ? 'stop' : 'play'" :size="14" />
                </button>
                <button class="btn-icon" title="刷新网站图标" :disabled="iconBusy === s.id" @click="refreshIcon(s)">
                  <Icon name="refresh" :size="14" :class="{ spin: iconBusy === s.id }" />
                </button>
                <button class="btn btn-ghost btn-xs" @click="openDetail(s)">详情</button>
              </div>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
  </div>

  <!-- Bottom -->
  <div class="grid cols-2">
    <div class="card">
      <div class="card-head tight">
        <div>
          <div class="card-title"><Icon name="server" :size="15" /> 系统与环境</div>
          <div class="card-desc">网关运行环境与资源概况</div>
        </div>
        <button class="btn btn-ghost btn-sm" @click="navigate('settings')">设置</button>
      </div>
      <div class="grid cols-2" style="gap:0 22px">
        <div class="kv"><span class="k">主机名</span><span class="v mono">{{ system.hostname || '—' }}</span></div>
        <div class="kv"><span class="k">系统</span><span class="v">{{ system.os_name }} · {{ data.platform }}</span></div>
        <div class="kv"><span class="k">局域网 IP</span><span class="v mono">{{ data.lan_ip || '—' }}</span></div>
        <div class="kv"><span class="k">IPv6</span><span class="v mono">{{ data.ipv6_enabled ? (data.lan_ipv6 || '未检测到') : '未启用' }}</span></div>
        <div class="kv"><span class="k">网关端口</span><span class="v mono">HTTP {{ data.http_port }} / HTTPS {{ data.https_port }}</span></div>
        <div class="kv"><span class="k">站点端口池</span><span class="v mono">{{ (data.site_port_range || []).join(' – ') }}</span></div>
        <div class="kv"><span class="k">Nginx 进程</span><span class="v">PID {{ data.nginx_process?.pid || '—' }} · {{ formatBytes(data.nginx_process?.rss || 0) }}</span></div>
        <div class="kv"><span class="k">数据目录</span><span class="v mono break">{{ data.data_dir || '—' }}</span></div>
        <div class="kv"><span class="k">可用证书</span><span class="v">{{ data.certs_total ?? 0 }} 张<span v-if="certSoon.length" style="color:var(--warn)"> · {{ certSoon.length }} 张即将到期</span></span></div>
        <div class="kv"><span class="k">活动网络</span><span class="v">{{ (system.net || []).slice(0, 2).map(n => n.name + ' ' + (n.ipv4 || '')).join(' · ') || '—' }}</span></div>
      </div>
    </div>

    <div class="card">
      <div class="card-head tight">
        <div>
          <div class="card-title"><Icon name="activity" :size="15" /> 最近动态</div>
          <div class="card-desc">站点操作、部署与系统事件</div>
        </div>
        <button class="btn btn-ghost btn-sm" @click="navigate('notifications')">通知中心</button>
      </div>
      <div v-if="!activity.length" class="empty" style="padding:18px">暂无动态</div>
      <div v-else class="timeline">
        <div v-for="(a, i) in activity.slice(0, 8)" :key="i" class="tl-item">
          <span class="tl-dot" :class="a.level"></span>
          <div class="tl-body">
            <div>{{ a.message }}</div>
            <div class="tl-time">{{ timeAgo(a.time) }} · {{ a.type }}</div>
          </div>
        </div>
      </div>
    </div>
  </div>

  <SiteDetailDrawer v-if="detail" :site="detail" @close="detail = null" @edit="editSite" @changed="load(true)" />
  <SiteEditor v-if="editing" :site="editing" :sites="sites" :saving="saving" @close="editing = null" @save="saveSite" />
</template>

<style scoped>
@media (max-width: 900px) {
  .charts-row { grid-template-columns: 1fr !important; }
}
</style>
