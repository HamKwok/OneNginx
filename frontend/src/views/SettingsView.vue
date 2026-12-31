<script setup>
import { ref, onMounted, onUnmounted, inject, watch, computed } from 'vue'
import { get, put, post } from '../api'
import { onEvent } from '../events'
import { fmtDateTime, formatBytes, debounce } from '../utils'
import Icon from '../components/Icon.vue'

const toast = inject('toast')
const refreshTick = inject('refreshTick')
const settings = ref({})
const info = ref({})
const overview = ref({})
const backups = ref([])
const form = ref({ system_cert_dir: '', le_email: '', http_port: 8080, https_port: 8443, icon_auto_refresh: 1440 })
const busy = ref(false)
const iconBusy = ref(false)
const reloading = ref(false)
const backing = ref(false)
const logName = ref('error')
const logText = ref('')
const logLoading = ref(false)
let offEvent = null

const refreshOptions = computed(() => {
  const opts = [
    { value: 0, label: '关闭自动刷新' },
    { value: 60, label: '每小时' },
    { value: 360, label: '每 6 小时' },
    { value: 720, label: '每 12 小时' },
    { value: 1440, label: '每天' },
    { value: 4320, label: '每 3 天' },
    { value: 10080, label: '每周' }
  ]
  const cur = Number(form.value.icon_auto_refresh)
  if (Number.isFinite(cur) && cur > 0 && !opts.some(o => o.value === cur)) {
    opts.push({ value: cur, label: `每 ${cur} 分钟` })
    opts.sort((a, b) => a.value - b.value)
  }
  return opts
})

async function load(quiet = false) {
  try {
    const [s, i, o, b] = await Promise.all([get('/settings'), get('/system/info'), get('/overview'), get('/settings/backups')])
    settings.value = s
    info.value = i
    overview.value = o
    backups.value = b.items || []
    form.value = {
      system_cert_dir: s.system_cert_dir || '',
      le_email: s.le_email || '',
      http_port: s.http_port,
      https_port: s.https_port,
      icon_auto_refresh: s.icon_auto_refresh ?? 1440
    }
    if (!quiet) loadLog()
  } catch (e) { toast(e.message, 'err') }
}
const reloadSoon = debounce(() => load(true), 400)
onMounted(async () => {
  await load()
  offEvent = onEvent(['settings', 'sites', 'certs'], reloadSoon)
})
onUnmounted(() => { if (offEvent) offEvent() })
watch(refreshTick, () => { load(); loadLog() })

async function save() {
  busy.value = true
  try {
    await put('/settings', {
      system_cert_dir: form.value.system_cert_dir.trim(),
      le_email: form.value.le_email.trim(),
      http_port: Number(form.value.http_port),
      https_port: Number(form.value.https_port),
      icon_auto_refresh: Number(form.value.icon_auto_refresh)
    })
    toast('设置已保存并应用')
    await load(true)
  } catch (e) { toast(e.message, 'err') } finally { busy.value = false }
}
async function reloadNginx() {
  reloading.value = true
  try {
    const r = await post('/settings/reload-nginx')
    toast(r.message)
    await load(true)
  } catch (e) { toast(e.message, 'err') } finally { reloading.value = false }
}
async function backup() {
  backing.value = true
  try {
    const r = await post('/settings/backup')
    toast(r.message)
    await load(true)
  } catch (e) { toast(e.message, 'err') } finally { backing.value = false }
}
async function refreshAllIcons() {
  iconBusy.value = true
  try {
    const r = await post('/icons/refresh')
    toast(`图标刷新完成：成功 ${r.refreshed} / ${r.total}`)
    await load(true)
  } catch (e) { toast(e.message, 'err') } finally { iconBusy.value = false }
}
async function loadLog() {
  logLoading.value = true
  try {
    const res = await get('/system/nginx-logs?name=' + logName.value)
    logText.value = res.content || ''
  } catch (e) { logText.value = '# ' + e.message } finally { logLoading.value = false }
}
function switchLog(n) { logName.value = n; loadLog() }

const iconRefreshLabel = computed(() => refreshOptions.value.find(o => o.value === Number(form.value.icon_auto_refresh))?.label || `每 ${form.value.icon_auto_refresh} 分钟`)
</script>

<template>
  <div class="grid cols-2" style="align-items:start">
    <div class="card">
      <div class="card-head">
        <div>
          <div class="card-title"><Icon name="sliders" :size="15" /> 基础设置</div>
          <div class="card-desc">证书目录、域名端口与 Let's Encrypt 邮箱</div>
        </div>
      </div>
      <div class="field" style="margin-bottom:12px">
        <label>系统证书目录（宿主机挂载路径）</label>
        <input class="input mono" v-model="form.system_cert_dir" placeholder="/etc/ssl 或 data/system-certs" />
        <span class="hint">docker-compose.yml 默认将宿主机 /etc/ssl 只读挂载到 /data/system-certs；本机测试时可指向本地目录</span>
      </div>
      <div class="field" style="margin-bottom:12px">
        <label>Let's Encrypt 邮箱</label>
        <input class="input" v-model="form.le_email" placeholder="you@example.com" />
      </div>
      <div class="form-grid">
        <div class="field">
          <label>网关 HTTP 端口</label>
          <input class="input" type="number" v-model.number="form.http_port" />
        </div>
        <div class="field">
          <label>网关 HTTPS 端口</label>
          <input class="input" type="number" v-model.number="form.https_port" />
        </div>
      </div>
      <div class="alert-banner info" style="margin-top:12px">
        <Icon name="info" :size="15" />
        <div>修改端口后会重新生成 Nginx 配置并热重载；如端口被占用会回滚并报错。</div>
      </div>
      <div class="row" style="margin-top:14px; justify-content:flex-end">
        <button class="btn btn-primary" :disabled="busy" @click="save"><Icon name="check" :size="14" /> {{ busy ? '保存中…' : '保存设置' }}</button>
      </div>
    </div>

    <div class="card">
      <div class="card-head">
        <div>
          <div class="card-title"><Icon name="image" :size="15" /> 网站图标刷新</div>
          <div class="card-desc">自动抓取站点 favicon 并缓存，支持自动定时刷新与手动刷新</div>
        </div>
        <span class="pill info">{{ iconRefreshLabel }}</span>
      </div>
      <div class="field" style="margin-bottom:12px">
        <label>自动刷新周期</label>
        <select class="select" v-model.number="form.icon_auto_refresh">
          <option v-for="o in refreshOptions" :key="o.value" :value="o.value">{{ o.label }}</option>
        </select>
        <span class="hint">定时刷新只更新自动抓取的图标；手动上传的自定义图标不会被覆盖。保存设置后生效。</span>
      </div>
      <div class="row gap-8 wrap">
        <button class="btn btn-ghost" :disabled="iconBusy" @click="refreshAllIcons">
          <Icon name="refresh" :size="15" :class="{ spin: iconBusy }" /> {{ iconBusy ? '刷新中…' : '立即刷新全部站点图标' }}
        </button>
        <span class="small muted">也可在单个站点上手动刷新或上传自定义图标</span>
      </div>
      <div class="card" style="background:var(--surface-2); margin-top:14px; padding:12px; box-shadow:none">
        <div class="small muted" style="margin-bottom:6px">图标更新机制</div>
        <div class="small" style="color:var(--text-2); line-height:1.7">
          · 图标地址携带文件版本号，刷新后自动失效旧缓存，浏览器立即显示新图标<br />
          · 站点文件上传、配置修改、部署完成后会自动重新抓取<br />
          · 图标按 <code>png / ico / svg / jpg / webp / gif</code> 魔数校验，拒绝错误页
        </div>
      </div>
    </div>
  </div>

  <div class="grid cols-2" style="align-items:start">
    <div class="card">
      <div class="card-head">
        <div>
          <div class="card-title"><Icon name="restart" :size="15" /> 维护工具</div>
          <div class="card-desc">配置校验、热重载与备份</div>
        </div>
        <span class="pill" :class="overview.nginx_ok ? 'ok' : 'err'">{{ overview.nginx_ok ? 'Nginx 正常' : 'Nginx 异常' }}</span>
      </div>
      <div class="row gap-8 wrap">
        <button class="btn btn-soft" :disabled="reloading" @click="reloadNginx"><Icon name="refresh" :size="15" :class="{ spin: reloading }" /> 校验并热重载 Nginx</button>
        <button class="btn btn-ghost" :disabled="backing" @click="backup"><Icon name="download" :size="15" /> {{ backing ? '备份中…' : '备份数据库与站点配置' }}</button>
      </div>
      <div class="section-title" style="margin-top:16px">最近一次配置校验</div>
      <div class="code-box" :style="overview.nginx_ok ? '' : 'border-color:var(--danger)'">{{ overview.nginx_message || '暂无输出' }}</div>
      <div v-if="overview.nginx_error" class="alert-banner err" style="margin-top:10px"><Icon name="alert" :size="15" /><div>{{ overview.nginx_error }}</div></div>
    </div>

    <div class="card">
      <div class="card-head">
        <div>
          <div class="card-title"><Icon name="server" :size="15" /> 运行环境</div>
          <div class="card-desc">当前平台、网关与可用运行时</div>
        </div>
      </div>
      <div class="grid cols-2" style="gap:0 20px">
        <div class="kv"><span class="k">运行平台</span><span class="v">{{ info.os }} / {{ info.arch }}</span></div>
        <div class="kv"><span class="k">Nginx 可执行文件</span><span class="v mono">{{ info.nginx_bin }}</span></div>
        <div class="kv"><span class="k">数据目录</span><span class="v mono break">{{ info.data_dir }}</span></div>
        <div class="kv"><span class="k">站点端口池</span><span class="v mono">{{ (info.site_port_range || []).join(' – ') }}</span></div>
        <div class="kv"><span class="k">内部端口池</span><span class="v mono">{{ (info.internal_port_range || []).join(' – ') }}</span></div>
        <div class="kv"><span class="k">IPv6</span><span class="v">{{ info.ipv6_enabled ? '双栈已启用' : '未启用' }} {{ info.lan_ipv6 ? '· ' + info.lan_ipv6 : '' }}</span></div>
      </div>
      <div class="section-title" style="margin-top:16px">运行时探测</div>
      <div class="row wrap gap-6">
        <span v-for="(ok, bin) in info.runtimes" :key="bin" class="tag" :class="ok ? 'ok' : ''">{{ bin }} · {{ ok ? '可用' : '未安装' }}</span>
      </div>
    </div>
  </div>

  <div class="grid cols-2" style="align-items:start">
    <div class="card">
      <div class="card-head">
        <div>
          <div class="card-title"><Icon name="download" :size="15" /> 配置备份记录</div>
          <div class="card-desc">数据库与 Nginx 配置每次备份的快照</div>
        </div>
        <button class="btn btn-ghost btn-sm" @click="load(true)"><Icon name="refresh" :size="13" /> 刷新</button>
      </div>
      <div v-if="!backups.length" class="empty" style="padding:20px">还没有备份记录</div>
      <div v-else class="stack-sm">
        <div v-for="b in backups.slice(0, 8)" :key="b.name" class="row between" style="padding:8px 10px;border:1px solid var(--border);border-radius:9px">
          <div>
            <div class="strong mono">{{ b.name }}</div>
            <div class="cell-sub mono break">{{ b.path }}</div>
          </div>
          <div style="text-align:right">
            <div class="small">{{ b.files }} 个文件 · {{ formatBytes(b.size_bytes) }}</div>
            <div class="cell-sub">{{ fmtDateTime(b.mod_time) }}</div>
          </div>
        </div>
      </div>
    </div>

    <div class="card">
      <div class="card-head">
        <div>
          <div class="card-title"><Icon name="terminal" :size="15" /> Nginx 日志</div>
          <div class="card-desc">查看主 Nginx 的错误日志与访问日志尾部</div>
        </div>
        <div class="row gap-6">
          <div class="seg">
            <button :class="{ active: logName === 'error' }" @click="switchLog('error')">error.log</button>
            <button :class="{ active: logName === 'access' }" @click="switchLog('access')">access.log</button>
          </div>
          <button class="btn btn-icon" title="刷新日志" @click="loadLog"><Icon name="refresh" :size="14" :class="{ spin: logLoading }" /></button>
        </div>
      </div>
      <pre class="code-box" style="min-height:240px; max-height:340px">{{ logText || '(暂无日志)' }}</pre>
    </div>
  </div>
</template>
