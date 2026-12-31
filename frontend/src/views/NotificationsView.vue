<script setup>
import { ref, reactive, computed, onMounted, onUnmounted, inject, watch } from 'vue'
import { get, put, post } from '../api'
import { onEvent } from '../events'
import { fmtDateTime, timeAgo, debounce } from '../utils'
import Icon from '../components/Icon.vue'

const toast = inject('toast')
const refreshTick = inject('refreshTick')
const status = ref({})
const config = reactive({
  base_url: '', service_id: '', token: '',
  push_enabled: true, commands_enabled: true,
  events: { site: true, deploy: true, cert: true, resource: true, nginx: true, backup: false }
})
const commands = ref([])
const saving = ref(false)
const testing = ref(false)
const loading = ref(true)
const showToken = ref(false)
let timer = null
let offEvent = null

const eventDefs = [
  { key: 'site', label: '站点事件', desc: '站点创建、启停、异常退出、健康检查失败' },
  { key: 'deploy', label: '部署结果', desc: '一键部署成功或失败' },
  { key: 'cert', label: '证书提醒', desc: '证书即将到期、已过期、签发成功' },
  { key: 'resource', label: '资源告警', desc: 'CPU / 内存 / 磁盘持续高于 90%' },
  { key: 'nginx', label: 'Nginx 异常', desc: '配置校验或重载失败' },
  { key: 'backup', label: '备份完成', desc: '配置备份生成提示' }
]

const recentLogs = computed(() => {
  const list = status.value.recent || []
  return [...list].reverse().slice(0, 24)
})
const kindMeta = {
  inbound: { label: '收到命令', cls: 'accent' },
  outbound: { label: '发送回复', cls: 'ok' },
  push: { label: '事件推送', cls: 'purple' },
  error: { label: '异常', cls: 'err' },
  system: { label: '系统', cls: '' }
}

function applyResponse(res) {
  const cfg = res.config || {}
  config.base_url = cfg.base_url || ''
  config.service_id = cfg.service_id || ''
  config.token = cfg.token || ''
  config.push_enabled = cfg.push_enabled !== false
  config.commands_enabled = cfg.commands_enabled !== false
  const ev = cfg.events || {}
  eventDefs.forEach(e => { config.events[e.key] = ev[e.key] !== undefined ? !!ev[e.key] : (e.key !== 'backup') })
  status.value = res.status || {}
  if (res.commands) commands.value = res.commands
}

async function load(quiet = false) {
  if (!quiet && loading.value) loading.value = true
  try {
    const res = await get('/clawhub/status')
    applyResponse(res)
  } catch (e) {
    if (!quiet) toast(e.message, 'err')
  } finally {
    loading.value = false
  }
}
const reloadSoon = debounce(() => load(true), 350)
onMounted(async () => {
  await load()
  timer = setInterval(() => { if (document.visibilityState === 'visible') load(true) }, 4000)
  offEvent = onEvent(['clawhub', 'activity', 'sites'], reloadSoon)
})
onUnmounted(() => {
  clearInterval(timer)
  if (offEvent) offEvent()
})
watch(refreshTick, () => load())

async function save() {
  saving.value = true
  try {
    const res = await put('/clawhub/config', {
      base_url: config.base_url.trim(),
      service_id: config.service_id.trim(),
      token: config.token.trim(),
      push_enabled: config.push_enabled,
      commands_enabled: config.commands_enabled,
      events: { ...config.events }
    })
    applyResponse({ config: res.config, status: res.status })
    toast('ClawHub 配置已保存')
    await load(true)
  } catch (e) { toast(e.message, 'err') } finally { saving.value = false }
}
async function testSend() {
  testing.value = true
  try {
    const res = await post('/clawhub/test')
    toast(res.message || '测试消息已发送')
    await load(true)
  } catch (e) { toast(e.message, 'err') } finally { testing.value = false }
}
async function resetCursor() {
  if (!confirm('重置命令游标后，下一轮只处理此后收到的新消息，历史消息不会被当作命令执行。确定继续？')) return
  try {
    await post('/clawhub/reset-cursor')
    toast('游标已重置')
    await load(true)
  } catch (e) { toast(e.message, 'err') }
}
async function clearLogs() {
  try {
    await post('/clawhub/clear-logs')
    await load(true)
  } catch (e) { toast(e.message, 'err') }
}
function togglePush() {
  config.push_enabled = !config.push_enabled
}
</script>

<template>
  <div class="hero-strip">
    <div>
      <div class="hero-title"><Icon name="bell" :size="17" /> ClawHub 消息集成</div>
      <div class="hero-sub">通过平台「服务账号」接收 OneNginx 事件推送，并在会话中远程执行状态查询与站点管理命令</div>
    </div>
    <div class="hero-chips">
      <span class="hero-chip" :class="status.configured ? (status.polling ? 'ok' : 'warn') : ''">
        <span class="dot" :class="status.polling ? 'ok' : (status.configured ? 'warn' : 'muted')"></span>
        {{ status.configured ? (status.polling ? '长轮询中' : '已配置 · 未轮询') : '未配置' }}
      </span>
      <span class="hero-chip" :class="status.push_enabled && status.configured ? 'ok' : ''">推送 {{ status.push_enabled ? '开启' : '关闭' }}</span>
      <span class="hero-chip">游标 ID {{ status.last_id ?? 0 }}</span>
    </div>
  </div>

  <div class="grid cols-2" style="align-items:start">
    <div class="card">
      <div class="card-head">
        <div>
          <div class="card-title"><Icon name="key" :size="15" /> 接入配置</div>
          <div class="card-desc">三项信息均来自 ClawHub「管理 → 服务」中的对应服务账号</div>
        </div>
      </div>
      <div class="form-grid">
        <div class="field span-2">
          <label>API 地址 *</label>
          <input class="input mono" v-model="config.base_url" placeholder="https://clawhub.example.com" />
          <span class="hint">平台部署域名，无需额外路径前缀</span>
        </div>
        <div class="field">
          <label>服务 ID *</label>
          <input class="input mono" v-model="config.service_id" placeholder="如 onenginx" />
          <span class="hint">对应服务会话 service:&lt;服务ID&gt;</span>
        </div>
        <div class="field">
          <label>Bearer Token *</label>
          <div class="row gap-6">
            <input class="input mono" :type="showToken ? 'text' : 'password'" v-model="config.token" placeholder="服务 Token" autocomplete="off" />
            <button class="btn btn-ghost btn-sm" type="button" @click="showToken = !showToken">{{ showToken ? '隐藏' : '显示' }}</button>
          </div>
          <span class="hint">用于所有 API 请求的 Authorization: Bearer 头</span>
        </div>
      </div>

      <div class="section-title" style="margin-top:18px">能力开关</div>
      <div class="stack-sm">
        <label class="switch"><input type="checkbox" v-model="config.push_enabled" /><i></i><span><b style="color:var(--text)">启用事件推送</b><span class="small muted"> · 将站点、部署、证书、资源告警等事件主动推送到会话</span></span></label>
        <label class="switch"><input type="checkbox" v-model="config.commands_enabled" /><i></i><span><b style="color:var(--text)">启用远程命令</b><span class="small muted"> · 长轮询拉取会话消息并解析 /命令 后回复</span></span></label>
      </div>

      <div class="section-title" style="margin-top:18px">推送事件类型</div>
      <div class="grid cols-2" style="gap:8px">
        <label v-for="e in eventDefs" :key="e.key" class="check" style="align-items:flex-start; padding:8px 10px; border:1px solid var(--border); border-radius:9px">
          <input type="checkbox" v-model="config.events[e.key]" style="margin-top:3px" />
          <span><b style="color:var(--text)">{{ e.label }}</b><br /><span class="small muted">{{ e.desc }}</span></span>
        </label>
      </div>

      <div class="row wrap gap-8" style="margin-top:16px; justify-content:flex-end">
        <button class="btn btn-ghost" :disabled="testing || !status.configured" @click="testSend"><Icon name="send" :size="14" :class="{ spin: testing }" /> {{ testing ? '发送中…' : '发送测试消息' }}</button>
        <button class="btn btn-primary" :disabled="saving" @click="save"><Icon name="check" :size="14" /> {{ saving ? '保存中…' : '保存配置' }}</button>
      </div>
    </div>

    <div class="stack">
      <div class="card">
        <div class="card-head tight">
          <div>
            <div class="card-title"><Icon name="activity" :size="15" /> 连接状态</div>
            <div class="card-desc">后台每 15 秒长轮询一次，有新消息立即返回</div>
          </div>
          <button class="btn btn-ghost btn-sm" @click="load()"><Icon name="refresh" :size="13" /> 刷新</button>
        </div>
        <div v-if="status.last_error" class="alert-banner err" style="margin-bottom:10px">
          <Icon name="alert" :size="15" /><div class="break">{{ status.last_error }}</div>
        </div>
        <div class="grid cols-2" style="gap:0 20px">
          <div class="kv"><span class="k">配置状态</span><span class="v"><span class="pill" :class="status.configured ? 'ok' : 'muted'">{{ status.configured ? '已配置' : '未配置' }}</span></span></div>
          <div class="kv"><span class="k">命令轮询</span><span class="v"><span class="pill" :class="status.polling ? 'ok' : 'muted'">{{ status.polling ? '运行中' : '未运行' }}</span></span></div>
          <div class="kv"><span class="k">最近轮询</span><span class="v">{{ status.last_poll_at ? timeAgo(status.last_poll_at) : '—' }}</span></div>
          <div class="kv"><span class="k">最近收到消息</span><span class="v">{{ status.last_inbound_at ? timeAgo(status.last_inbound_at) : '—' }}</span></div>
          <div class="kv"><span class="k">最近发送消息</span><span class="v">{{ status.last_sent_at ? timeAgo(status.last_sent_at) : '—' }}</span></div>
          <div class="kv"><span class="k">历史游标</span><span class="v mono">#{{ status.last_id ?? 0 }} · {{ status.cursor_ready ? '已初始化' : '待初始化' }}</span></div>
        </div>
        <div class="row gap-8 wrap" style="margin-top:12px">
          <button class="btn btn-ghost btn-sm" @click="resetCursor">重置命令游标</button>
          <button class="btn btn-ghost btn-sm" @click="clearLogs">清空日志</button>
        </div>
        <div class="alert-banner info" style="margin-top:12px">
          <Icon name="info" :size="15" />
          <div>在 ClawHub 任意会话右上角「消息转发规则」中，将收到的消息转发到本服务账号；开启「显式附带引用内容」后，引用回复所需的原文与结构化字段会完整带到服务端。</div>
        </div>
      </div>

      <div class="card">
        <div class="card-head tight">
          <div>
            <div class="card-title"><Icon name="terminal" :size="15" /> 支持的命令</div>
            <div class="card-desc">在会话中直接发送，支持带 / 或不带 / 的中文别名；回复会引用你的命令消息</div>
          </div>
        </div>
        <div class="stack-sm" style="max-height:430px; overflow-y:auto">
          <div v-for="c in commands" :key="c.cmd" style="padding:8px 10px; border:1px solid var(--border); border-radius:9px">
            <div class="row gap-6 wrap">
              <code class="tag accent">{{ c.cmd }}</code>
              <code v-if="c.args" class="small muted mono">{{ c.args }}</code>
              <span v-for="a in c.aliases" :key="a" class="tag">{{ a }}</span>
            </div>
            <div class="small muted" style="margin-top:4px">{{ c.desc }}</div>
          </div>
        </div>
      </div>
    </div>
  </div>

  <div class="card">
    <div class="card-head tight">
      <div>
        <div class="card-title"><Icon name="message" :size="15" /> 消息记录</div>
        <div class="card-desc">最近收到的命令、发出的回复与事件推送（仅保存在内存中，最多 80 条）</div>
      </div>
      <div class="small muted">点击保存配置后配置立即生效</div>
    </div>
    <div v-if="!recentLogs.length" class="empty" style="padding:24px">暂无消息记录</div>
    <div v-else class="timeline">
      <div v-for="(l, i) in recentLogs" :key="i" class="tl-item">
        <span class="tl-dot" :class="l.kind === 'error' ? 'error' : (l.kind === 'inbound' ? 'info' : 'success')"></span>
        <div class="tl-body">
          <div class="row gap-6 wrap" style="margin-bottom:3px">
            <span class="tag" :class="kindMeta[l.kind]?.cls">{{ kindMeta[l.kind]?.label || l.kind }}</span>
            <span v-if="l.message_id" class="small faint mono">消息 #{{ l.message_id }}</span>
            <span class="small faint">{{ fmtDateTime(l.time) }}</span>
          </div>
          <div class="break" style="white-space:pre-wrap">{{ l.ok ? l.text : (l.error || l.text) }}</div>
        </div>
      </div>
    </div>
  </div>
</template>
