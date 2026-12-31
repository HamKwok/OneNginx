<script setup>
import { ref, computed, watch, onMounted, onUnmounted, inject, nextTick } from 'vue'
import Icon from './Icon.vue'
import { get, post, del } from '../api'
import { formatBytes, formatUptime, timeAgo, fmtDateTime, fmtNum, pct, typeLabel, typeTag, typeIcon, isDynamicType, siteStatus, healthMeta, copyText } from '../utils'

const props = defineProps({ site: { type: Object, required: true } })
const emit = defineEmits(['close', 'edit', 'changed'])
const toast = inject('toast')

const detail = ref(props.site)
const tab = ref('overview')
const loading = ref(false)
const busy = ref(false)
const logName = ref('app.log')
const logText = ref('')
const logAuto = ref(true)
const logLoading = ref(false)
const configText = ref('')
const configLoading = ref(false)
const iconInput = ref(null)
const preRef = ref(null)
let logTimer = null
let detailTimer = null

watch(() => props.site, (v) => { if (v) detail.value = { ...detail.value, ...v } }, { deep: true })

const isDynamic = computed(() => isDynamicType(detail.value.type))
const status = computed(() => siteStatus(detail.value))
const health = computed(() => healthMeta(detail.value))
const acc = computed(() => detail.value.stats || {})
const proc = computed(() => detail.value.process || null)
const disk = computed(() => detail.value.disk || { bytes: 0, files: 0 })
const iconInfo = computed(() => detail.value.icon_info || { exists: false })

async function loadDetail(quiet = false) {
  if (!quiet) loading.value = true
  try {
    const res = await get('/sites/' + props.site.id)
    detail.value = res
  } catch (e) {
    if (!quiet) toast(e.message, 'err')
  } finally {
    loading.value = false
  }
}

onMounted(async () => {
  await loadDetail()
  selectDefaultLog()
  loadLog()
  detailTimer = setInterval(() => {
    if (tab.value === 'overview') loadDetail(true)
  }, 4000)
})
onUnmounted(() => {
  clearInterval(detailTimer)
  clearInterval(logTimer)
})

function selectDefaultLog() {
  logName.value = isDynamic.value ? 'app.log' : 'access.log'
}

async function switchTab(t) {
  tab.value = t
  if (t === 'logs') {
    loadLog()
    startLogTimer()
  } else {
    stopLogTimer()
  }
  if (t === 'config') loadConfig()
  if (t === 'overview') loadDetail(true)
}

async function loadLog(quiet = false) {
  if (!quiet) logLoading.value = true
  try {
    const res = await get(`/sites/${props.site.id}/logs?name=${encodeURIComponent(logName.value)}`)
    logText.value = res.content || ''
    if (logAuto.value) {
      await nextTick()
      if (preRef.value) preRef.value.scrollTop = preRef.value.scrollHeight
    }
  } catch (e) {
    if (!quiet) logText.value = e.message
  } finally {
    logLoading.value = false
  }
}
function pickLog(name) {
  logName.value = name
  loadLog()
}
function startLogTimer() {
  stopLogTimer()
  if (logAuto.value) logTimer = setInterval(() => loadLog(true), 2500)
}
function stopLogTimer() {
  if (logTimer) { clearInterval(logTimer); logTimer = null }
}
function toggleLogAuto() {
  logAuto.value = !logAuto.value
  if (logAuto.value) startLogTimer()
  else stopLogTimer()
}

async function loadConfig() {
  configLoading.value = true
  try {
    const res = await get(`/sites/${props.site.id}/config`)
    configText.value = res.config || ''
  } catch (e) {
    configText.value = '# 加载失败：' + e.message
  } finally {
    configLoading.value = false
  }
}

async function doAction(act) {
  if (busy.value) return
  busy.value = true
  try {
    const res = await post(`/sites/${props.site.id}/action`, { action: act })
    detail.value = { ...detail.value, ...res }
    toast(act === 'start' ? '站点已启动' : act === 'stop' ? '站点已停止' : '站点已重启')
    emit('changed')
  } catch (e) {
    toast(e.message, 'err')
    loadDetail(true)
  } finally {
    busy.value = false
  }
}

async function refreshIcon() {
  busy.value = true
  try {
    const res = await post(`/sites/${props.site.id}/icon/refresh`)
    detail.value = { ...detail.value, icon_url: res.url, icon_info: res.info }
    toast('已刷新网站图标')
    emit('changed')
  } catch (e) {
    toast(e.message, 'err')
  } finally {
    busy.value = false
  }
}

async function uploadIcon(ev) {
  const file = ev.target.files?.[0]
  ev.target.value = ''
  if (!file) return
  busy.value = true
  const fd = new FormData()
  fd.append('file', file)
  try {
    const res = await post(`/sites/${props.site.id}/icon`, fd)
    detail.value = { ...detail.value, icon_url: res.url, icon_info: res.info }
    toast('自定义图标已保存')
    emit('changed')
  } catch (e) {
    toast(e.message, 'err')
  } finally {
    busy.value = false
  }
}

async function resetIcon() {
  busy.value = true
  try {
    await del(`/sites/${props.site.id}/icon`)
    toast('已清除图标')
    await loadDetail(true)
    emit('changed')
  } catch (e) {
    toast(e.message, 'err')
  } finally {
    busy.value = false
  }
}

async function copy(text, label = '链接') {
  if (!text) return
  const ok = await copyText(text)
  toast(ok ? `${label}已复制` : '复制失败', ok ? 'ok' : 'warn')
}

const recentMax = computed(() => Math.max(1, ...(acc.value.recent || [])))
</script>

<template>
  <div class="drawer-mask" @click.self="emit('close')">
    <aside class="drawer">
      <div class="drawer-head">
        <div class="row top" style="gap:12px; flex:1; min-width:0">
          <span class="site-icon lg">
            <Icon :name="typeIcon[detail.type] || 'layers'" :size="18" />
            <img v-if="detail.icon_url && iconInfo.exists" :src="detail.icon_url" alt="" @error="$event.target.remove()" />
          </span>
          <div style="min-width:0; flex:1">
            <div class="row gap-8 wrap" style="align-items:center">
              <h3 style="font-size:15px">{{ detail.name }}</h3>
              <span class="tag" :class="typeTag[detail.type]">{{ typeLabel[detail.type] || detail.type }}</span>
              <span class="pill" :class="status.cls">{{ status.label }}</span>
              <span v-if="detail.health?.checked_at" class="pill" :class="health.cls">{{ health.label }}</span>
            </div>
            <div class="row gap-8 wrap" style="margin-top:5px">
              <a v-if="detail.url" class="small" :href="detail.url" target="_blank" rel="noopener">{{ detail.url }}</a>
              <button v-if="detail.url" class="btn-link" @click="copy(detail.url)">复制</button>
              <span v-if="detail.ipv6_url" class="small muted mono">{{ detail.ipv6_url }}</span>
            </div>
          </div>
        </div>
        <button class="btn-icon" @click="emit('close')"><Icon name="close" /></button>
      </div>

      <div class="drawer-body">
        <div v-if="detail.status_message" class="alert-banner err" style="margin-bottom:12px">
          <Icon name="alert" :size="15" /><div>{{ detail.status_message }}</div>
        </div>

        <div class="row wrap gap-6" style="margin-bottom:14px">
          <button class="btn btn-sm" :class="detail.enabled ? 'btn-ghost' : 'btn-primary'" :disabled="busy" @click="doAction(detail.enabled ? 'stop' : 'start')">
            <Icon :name="detail.enabled ? 'stop' : 'play'" :size="13" /> {{ detail.enabled ? '停止' : '启动' }}
          </button>
          <button class="btn btn-ghost btn-sm" :disabled="busy || !detail.enabled" @click="doAction('restart')">
            <Icon name="restart" :size="13" /> 重启
          </button>
          <button class="btn btn-ghost btn-sm" @click="emit('edit', detail)"><Icon name="edit" :size="13" /> 编辑配置</button>
          <button class="btn btn-ghost btn-sm" :disabled="busy" @click="refreshIcon"><Icon name="refresh" :size="13" /> 刷新图标</button>
          <label class="btn btn-ghost btn-sm" style="cursor:pointer">
            <Icon name="image" :size="13" /> 上传图标
            <input ref="iconInput" type="file" accept="image/png,image/jpeg,image/webp,image/svg+xml,image/x-icon" style="display:none" @change="uploadIcon" />
          </label>
          <button v-if="iconInfo.source === 'custom'" class="btn btn-ghost btn-sm" :disabled="busy" @click="resetIcon" title="清除自定义图标，恢复自动抓取">恢复自动</button>
        </div>

        <div class="tabs">
          <button class="tab" :class="{ active: tab === 'overview' }" @click="switchTab('overview')">监控概览</button>
          <button class="tab" :class="{ active: tab === 'logs' }" @click="switchTab('logs')">日志</button>
          <button class="tab" :class="{ active: tab === 'config' }" @click="switchTab('config')">Nginx 配置</button>
        </div>

        <template v-if="tab === 'overview'">
          <div class="grid cols-2" style="margin-bottom:14px">
            <div class="card" style="padding:14px">
              <div class="section-title">访问统计</div>
              <div class="stat-value" style="font-size:20px">{{ fmtNum(acc.total || 0) }}<small>独立访问</small></div>
              <div class="stat-extra">
                <span>今日 <b>{{ acc.today || 0 }}</b></span>
                <span>有效请求 <b>{{ acc.requests || 0 }}</b></span>
                <span>总请求 <b>{{ acc.all_requests || 0 }}</b></span>
              </div>
              <div class="grid cols-3" style="margin-top:12px; gap:8px">
                <div><div class="small muted">错误请求</div><div class="strong">{{ acc.errors || 0 }} <span class="small muted">/ 5xx {{ acc.errors_5xx || 0 }}</span></div></div>
                <div><div class="small muted">平均延迟</div><div class="strong">{{ acc.avg_latency_ms ? Math.round(acc.avg_latency_ms) + ' ms' : '—' }}</div></div>
                <div><div class="small muted">响应流量</div><div class="strong">{{ formatBytes(acc.bytes || 0) }}</div></div>
              </div>
              <div class="heat" style="margin-top:12px" :title="'最近 30 分钟每分钟请求数'">
                <i v-for="(n, i) in (acc.recent || [])" :key="i" :style="{ height: Math.max(3, (n / recentMax) * 100) + '%', opacity: n ? 0.85 : 0.15 }"></i>
              </div>
              <div class="small faint" style="margin-top:4px">最近 30 分钟请求分布</div>
            </div>

            <div class="card" style="padding:14px">
              <div class="section-title">磁盘与健康</div>
              <div class="row between" style="margin-bottom:6px">
                <span class="small muted">站点目录占用</span>
                <b>{{ formatBytes(disk.bytes) }}</b>
              </div>
              <div class="small muted">{{ fmtNum(disk.files) }} 个文件 · 缓存每 30 秒更新</div>
              <div style="margin-top:14px" class="kv"><span class="k">健康检查</span><span class="v"><span class="pill" :class="health.cls">{{ health.known ? (health.ok ? '正常' : '异常') : '待检测' }}</span></span></div>
              <div class="kv"><span class="k">最近状态码</span><span class="v mono">{{ acc.last_status || '—' }}</span></div>
              <div class="kv"><span class="k">最近检测</span><span class="v">{{ detail.health?.checked_at ? timeAgo(detail.health.checked_at) : '—' }}</span></div>
              <div class="kv"><span class="k">最近访问</span><span class="v mono">{{ acc.last_visit || '—' }}</span></div>
            </div>
          </div>

          <div v-if="isDynamic" class="card" style="padding:14px; margin-bottom:14px">
            <div class="section-title row between">
              <span>进程信息</span>
              <span class="pill" :class="proc?.running ? 'ok' : 'muted'">{{ proc?.running ? '运行中' : '未运行' }}</span>
            </div>
            <div class="grid cols-4" style="gap:10px">
              <div><div class="small muted">PID</div><div class="strong mono">{{ proc?.running ? proc.pid : '—' }}</div></div>
              <div><div class="small muted">CPU</div><div class="strong">{{ proc?.running ? pct(proc.cpu_percent) : '—' }}</div></div>
              <div><div class="small muted">内存 RSS</div><div class="strong">{{ proc?.running ? formatBytes(proc.rss) : '—' }}</div></div>
              <div><div class="small muted">线程 / 句柄</div><div class="strong">{{ proc?.running ? `${proc.threads} / ${proc.handles}` : '—' }}</div></div>
              <div><div class="small muted">运行时长</div><div class="strong">{{ proc?.running ? formatUptime(proc.uptime_sec) : '—' }}</div></div>
              <div><div class="small muted">自动重启</div><div class="strong">{{ proc?.restarts ?? 0 }} 次</div></div>
              <div><div class="small muted">内部端口</div><div class="strong mono">{{ proc?.internal_port || detail.internal_port || '—' }}</div></div>
              <div><div class="small muted">虚拟内存</div><div class="strong">{{ proc?.running ? formatBytes(proc.vmem) : '—' }}</div></div>
            </div>
            <div v-if="proc?.command" style="margin-top:10px">
              <div class="small muted" style="margin-bottom:3px">启动指令</div>
              <div class="code-box light" style="max-height:70px">{{ proc.command }}</div>
            </div>
          </div>
          <div v-else class="alert-banner info" style="margin-bottom:14px">
            <Icon name="info" :size="15" />
            <div>该站点由 Nginx 直接提供服务，不产生独立应用进程；CPU / 内存占用体现在 Nginx 进程上。</div>
          </div>

          <div class="card" style="padding:14px; margin-bottom:14px">
            <div class="section-title">基本信息</div>
            <div class="kv"><span class="k">站点 ID</span><span class="v mono">{{ detail.id }}</span></div>
            <div v-if="detail.port" class="kv"><span class="k">对外端口</span><span class="v mono">{{ detail.port }}</span></div>
            <div v-if="detail.internal_port" class="kv"><span class="k">内部端口</span><span class="v mono">{{ detail.internal_port }}</span></div>
            <div class="kv"><span class="k">站点目录</span><span class="v mono break">{{ detail.site_dir || '—' }} / {{ detail.doc_root || '.' }}</span></div>
            <div v-if="detail.upstream" class="kv"><span class="k">上游地址</span><span class="v mono">{{ detail.upstream }}</span></div>
            <div v-if="detail.domains?.length" class="kv"><span class="k">绑定域名</span><span class="v mono">{{ detail.domains.join(', ') }}</span></div>
            <div class="kv"><span class="k">创建时间</span><span class="v">{{ fmtDateTime(detail.created_at) }}</span></div>
            <div class="kv"><span class="k">更新时间</span><span class="v">{{ fmtDateTime(detail.updated_at) }}</span></div>
            <div v-if="detail.description" class="kv"><span class="k">描述</span><span class="v">{{ detail.description }}</span></div>
          </div>

          <div v-if="detail.proxies?.length" class="card" style="padding:14px">
            <div class="section-title">关联反向代理</div>
            <div v-for="p in detail.proxies" :key="p.id" class="row between" style="padding:6px 0; border-bottom:1px dashed var(--border)">
              <div>
                <div class="strong">{{ p.name }}</div>
                <a class="small" :href="p.url || '#'" target="_blank" rel="noopener">{{ p.url || p.domains?.join(', ') }}</a>
              </div>
              <span class="pill" :class="p.enabled ? 'ok' : 'muted'">{{ p.enabled ? '运行中' : '已停止' }}</span>
            </div>
          </div>
        </template>

        <template v-else-if="tab === 'logs'">
          <div class="row between wrap gap-8" style="margin-bottom:10px">
            <div class="seg">
              <button v-for="n in ['app.log', 'build.log', 'access.log', 'error.log']" :key="n" :class="{ active: logName === n }" @click="pickLog(n)">{{ n.replace('.log', '') }}</button>
            </div>
            <div class="row gap-8">
              <label class="switch"><input type="checkbox" :checked="logAuto" @change="toggleLogAuto" /><i></i>自动刷新</label>
              <button class="btn btn-ghost btn-sm" :disabled="logLoading" @click="loadLog()"><Icon name="refresh" :size="13" :class="{ spin: logLoading }" /> 刷新</button>
            </div>
          </div>
          <pre ref="preRef" class="code-box" style="min-height:340px; max-height:56vh">{{ logText || '(暂无日志)' }}</pre>
        </template>

        <template v-else>
          <div class="row between" style="margin-bottom:10px">
            <span class="small muted">以下为当前启用状态下生成的 Nginx server 配置{{ detail.enabled ? '' : '（站点当前未启用）' }}</span>
            <div class="row gap-6">
              <button class="btn btn-ghost btn-sm" @click="loadConfig"><Icon name="refresh" :size="13" :class="{ spin: configLoading }" /> 刷新</button>
              <button class="btn btn-ghost btn-sm" @click="copy(configText, '配置')"><Icon name="copy" :size="13" /> 复制</button>
            </div>
          </div>
          <pre class="code-box" style="min-height:340px; max-height:58vh">{{ configText || '(加载中…)' }}</pre>
        </template>
      </div>
    </aside>
  </div>
</template>
