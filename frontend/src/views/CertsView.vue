<script setup>
import { ref, computed, onMounted, onUnmounted, inject, watch } from 'vue'
import { get, post, del } from '../api'
import { onEvent } from '../events'
import { daysLeft, shortDate, formatBytes, fmtDateTime, debounce } from '../utils'
import Icon from '../components/Icon.vue'

const toast = inject('toast')
const refreshTick = inject('refreshTick')
const certs = ref([])
const system = ref({ dir: '', certs: [] })
const loading = ref(false)
const scanning = ref(false)
const busy = ref('')
const showUpload = ref(false)
const showLE = ref(false)
const showSelf = ref(false)
const upName = ref('')
const upCert = ref(null)
const upKey = ref(null)
const leDomain = ref('')
const leEmail = ref('')
const selfDomain = ref('localhost')
let offEvent = null

const sourceLabel = { system: '系统证书', upload: '手动上传', letsencrypt: "Let's Encrypt", selfsigned: '自签证书' }
const sourceTag = { system: 'accent', upload: '', letsencrypt: 'warn', selfsigned: 'purple' }

const stats = computed(() => {
  const list = certs.value
  let expiring = 0, expired = 0, le = 0
  list.forEach(c => {
    const d = daysLeft(c.expires_at)
    if (d !== null && d <= 0) expired++
    else if (d !== null && d <= 30) expiring++
    if (c.source === 'letsencrypt') le++
  })
  return { total: list.length, expiring, expired, le }
})

async function load(quiet = false) {
  if (!quiet) loading.value = true
  try {
    const [c, s] = await Promise.all([get('/certs'), get('/certs/system')])
    certs.value = c
    system.value = s
  } catch (e) { toast(e.message, 'err') } finally { loading.value = false }
}
const reloadSoon = debounce(() => load(true), 300)
onMounted(async () => {
  await load()
  offEvent = onEvent(['certs', 'sites'], reloadSoon)
})
onUnmounted(() => { if (offEvent) offEvent() })
watch(refreshTick, () => load())

async function scan() {
  scanning.value = true
  try {
    system.value = await get('/certs/system')
    toast(`在 ${system.value.dir} 扫描到 ${system.value.certs.length} 个证书文件`)
  } catch (e) { toast(e.message, 'err') } finally { scanning.value = false }
}
async function adopt(c) {
  busy.value = 'adopt:' + c.name
  try {
    await post('/certs/adopt', c)
    toast('已加入证书库')
    await load(true)
  } catch (e) { toast(e.message, 'err') } finally { busy.value = '' }
}
async function uploadCert() {
  if (!upCert.value || !upKey.value) { toast('请同时选择证书与私钥', 'warn'); return }
  busy.value = 'upload'
  const fd = new FormData()
  fd.append('name', upName.value || '上传证书')
  fd.append('cert', upCert.value)
  fd.append('key', upKey.value)
  try {
    await post('/certs/upload', fd)
    toast('证书已保存')
    showUpload.value = false
    upName.value = ''
    upCert.value = null
    upKey.value = null
    await load(true)
  } catch (e) { toast(e.message, 'err') } finally { busy.value = '' }
}
async function selfSigned() {
  if (!selfDomain.value.trim()) { toast('请填写域名', 'warn'); return }
  busy.value = 'self'
  try {
    await post('/certs/selfsigned', { domain: selfDomain.value.trim() })
    toast('自签证书已生成')
    showSelf.value = false
    await load(true)
  } catch (e) { toast(e.message, 'err') } finally { busy.value = '' }
}
async function issueLE() {
  if (!leDomain.value.trim()) { toast('请填写域名', 'warn'); return }
  busy.value = 'le'
  try {
    await post('/certs/le', { domain: leDomain.value.trim(), email: leEmail.value.trim() })
    toast("Let's Encrypt 证书签发成功")
    showLE.value = false
    await load(true)
  } catch (e) { toast(e.message, 'err') } finally { busy.value = '' }
}
async function renew(c) {
  busy.value = 'renew:' + c.id
  try {
    await post(`/certs/${c.id}/renew`)
    toast(`证书「${c.name}」已续期`)
    await load(true)
  } catch (e) { toast(e.message, 'err') } finally { busy.value = '' }
}
async function setDefault(c) {
  try {
    await post('/certs/' + c.id + '/default')
    toast('已设为默认证书')
    await load(true)
  } catch (e) { toast(e.message, 'err') }
}
async function remove(c) {
  if (!confirm(`确定删除证书「${c.name}」吗？`)) return
  try {
    await del('/certs/' + c.id)
    toast('已删除')
    await load(true)
  } catch (e) { toast(e.message, 'err') }
}
function expiry(c) {
  const d = daysLeft(c.expires_at)
  if (d === null) return { label: '未知', cls: 'muted', width: 0 }
  if (d <= 0) return { label: '已过期', cls: 'err', width: 100 }
  if (d <= 7) return { label: `剩余 ${d} 天`, cls: 'err', width: Math.min(100, (d / 30) * 100) }
  if (d <= 30) return { label: `剩余 ${d} 天`, cls: 'warn', width: Math.min(100, (d / 30) * 100) }
  return { label: `剩余 ${d} 天`, cls: 'ok', width: 100 }
}
</script>

<template>
  <div class="grid cols-4 keep-2">
    <div class="card stat-card">
      <div class="stat-icon blue"><Icon name="shield" /></div>
      <div class="stat-meta"><div class="stat-value">{{ stats.total }}</div><div class="stat-label">证书库总数</div></div>
    </div>
    <div class="card stat-card">
      <div class="stat-icon amber"><Icon name="clock" /></div>
      <div class="stat-meta"><div class="stat-value">{{ stats.expiring }}</div><div class="stat-label">30 天内到期</div></div>
    </div>
    <div class="card stat-card">
      <div class="stat-icon red"><Icon name="alert" /></div>
      <div class="stat-meta"><div class="stat-value">{{ stats.expired }}</div><div class="stat-label">已过期</div></div>
    </div>
    <div class="card stat-card">
      <div class="stat-icon green"><Icon name="globe" /></div>
      <div class="stat-meta"><div class="stat-value">{{ stats.le }}</div><div class="stat-label">Let's Encrypt 证书</div></div>
    </div>
  </div>

  <div class="card flush">
    <div class="card-head" style="padding:16px 18px 0">
      <div>
        <div class="card-title"><Icon name="shield" :size="15" /> 证书库</div>
        <div class="card-desc">在反向代理中选中证书即可开启 HTTPS，Let's Encrypt 证书到期前 30 天会自动续期</div>
      </div>
      <div class="row gap-8 wrap">
        <button class="btn btn-ghost btn-sm" @click="load()"><Icon name="refresh" :size="14" :class="{ spin: loading }" /> 刷新</button>
        <button class="btn btn-ghost btn-sm" @click="showUpload = true"><Icon name="upload" :size="14" /> 上传 PEM</button>
        <button class="btn btn-ghost btn-sm" @click="showSelf = true"><Icon name="plus" :size="14" /> 生成自签</button>
        <button class="btn btn-primary btn-sm" @click="showLE = true"><Icon name="globe" :size="14" /> LE 自动签发</button>
      </div>
    </div>
    <div v-if="!certs.length" class="empty">
      <div class="empty-icon"><Icon name="shield" :size="20" /></div>
      还没有证书，可从系统证书目录采纳，或上传一对 PEM 文件、申请 Let's Encrypt 证书
    </div>
    <div v-else class="table-wrap">
      <table class="table responsive">
        <thead>
          <tr><th>名称 / 路径</th><th>来源</th><th>覆盖域名</th><th>有效期</th><th style="text-align:right">操作</th></tr>
        </thead>
        <tbody>
          <tr v-for="c in certs" :key="c.id">
            <td data-label="名称">
              <div class="cell-main">{{ c.name }} <span v-if="c.is_default" class="tag ok">默认</span></div>
              <div class="cell-sub mono break">{{ c.cert_path }}</div>
            </td>
            <td data-label="来源"><span class="tag" :class="sourceTag[c.source]">{{ sourceLabel[c.source] || c.source }}</span></td>
            <td data-label="覆盖域名" class="small mono">{{ c.domains?.join(', ') || '—' }}</td>
            <td data-label="有效期" style="min-width:150px">
              <div class="row between" style="margin-bottom:4px">
                <span class="pill" :class="expiry(c).cls">{{ expiry(c).label }}</span>
                <span class="small muted">{{ shortDate(c.expires_at) }}</span>
              </div>
              <div class="progress-line"><i :style="{ width: expiry(c).width + '%', background: expiry(c).cls === 'err' ? 'var(--danger)' : expiry(c).cls === 'warn' ? 'var(--warn)' : 'var(--success)' }"></i></div>
            </td>
            <td data-label="操作">
              <div class="actions">
                <button v-if="c.source === 'letsencrypt'" class="btn btn-ghost btn-xs" :disabled="busy === 'renew:' + c.id" @click="renew(c)">
                  <Icon name="refresh" :size="12" :class="{ spin: busy === 'renew:' + c.id }" /> 续期
                </button>
                <button v-if="!c.is_default" class="btn btn-ghost btn-xs" @click="setDefault(c)">设为默认</button>
                <button class="btn-icon" title="删除" style="color:var(--danger)" @click="remove(c)"><Icon name="trash" :size="14" /></button>
              </div>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
  </div>

  <div class="card flush">
    <div class="card-head" style="padding:16px 18px 0">
      <div>
        <div class="card-title"><Icon name="folder" :size="15" /> 系统证书目录</div>
        <div class="card-desc">挂载目录：<code class="mono">{{ system.dir }}</code>（Compose 中通过 SYSTEM_CERT_DIR 只读挂载宿主机证书目录）</div>
      </div>
      <button class="btn btn-soft btn-sm" :disabled="scanning" @click="scan"><Icon name="search" :size="14" :class="{ spin: scanning }" /> 重新扫描</button>
    </div>
    <div v-if="!system.certs?.length" class="empty">未在系统证书目录发现可配对的 .crt/.pem 与 .key 文件</div>
    <div v-else class="table-wrap">
      <table class="table responsive">
        <thead><tr><th>文件</th><th>域名</th><th>有效期</th><th>状态</th><th style="text-align:right">操作</th></tr></thead>
        <tbody>
          <tr v-for="(c, i) in system.certs" :key="i">
            <td data-label="文件">
              <div class="cell-main break" style="font-weight:500">{{ c.name }}</div>
              <div class="cell-sub mono break">{{ c.key_path || '未找到同名私钥' }}</div>
            </td>
            <td data-label="域名" class="small mono">{{ c.domains?.join(', ') || '—' }}</td>
            <td data-label="有效期" class="small">
              <span v-if="c.expires_at">{{ daysLeft(c.expires_at) > 0 ? `剩余 ${daysLeft(c.expires_at)} 天` : '已过期' }}</span>
              <span v-else>—</span>
            </td>
            <td data-label="状态">
              <span class="pill" :class="c.valid ? 'ok' : 'err'">{{ c.valid ? '可用' : '不可用' }}</span>
              <div v-if="c.error" class="cell-sub" style="color:var(--danger)">{{ c.error }}</div>
            </td>
            <td data-label="操作">
              <div class="actions">
                <button class="btn btn-ghost btn-sm" :disabled="!c.valid || busy === 'adopt:' + c.name" @click="adopt(c)">加入证书库</button>
              </div>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
  </div>

  <div v-if="showUpload" class="modal-mask" @click.self="showUpload = false">
    <div class="modal sm">
      <div class="modal-head"><h3>上传证书</h3><button class="btn-icon" @click="showUpload = false"><Icon name="close" /></button></div>
      <div class="modal-body">
        <div class="field" style="margin-bottom:12px"><label>名称</label><input class="input" v-model="upName" placeholder="例如：example.com" /></div>
        <div class="field" style="margin-bottom:12px"><label>证书文件（fullchain.pem / .crt）</label><input class="input" type="file" @change="upCert = $event.target.files[0]" /></div>
        <div class="field"><label>私钥文件（privkey.pem / .key）</label><input class="input" type="file" @change="upKey = $event.target.files[0]" /></div>
      </div>
      <div class="modal-foot">
        <button class="btn btn-ghost" @click="showUpload = false">取消</button>
        <button class="btn btn-primary" :disabled="busy === 'upload'" @click="uploadCert">保存证书</button>
      </div>
    </div>
  </div>

  <div v-if="showSelf" class="modal-mask" @click.self="showSelf = false">
    <div class="modal sm">
      <div class="modal-head"><h3>生成自签证书</h3><button class="btn-icon" @click="showSelf = false"><Icon name="close" /></button></div>
      <div class="modal-body">
        <div class="field">
          <label>域名</label>
          <input class="input" v-model="selfDomain" placeholder="localhost 或 *.example.com" />
          <span class="hint">适用于内网 HTTPS 测试，浏览器会提示不受信任</span>
        </div>
      </div>
      <div class="modal-foot">
        <button class="btn btn-ghost" @click="showSelf = false">取消</button>
        <button class="btn btn-primary" :disabled="busy === 'self'" @click="selfSigned">{{ busy === 'self' ? '生成中…' : '生成' }}</button>
      </div>
    </div>
  </div>

  <div v-if="showLE" class="modal-mask" @click.self="showLE = false">
    <div class="modal sm">
      <div class="modal-head"><h3>Let's Encrypt 自动签发</h3><button class="btn-icon" @click="showLE = false"><Icon name="close" /></button></div>
      <div class="modal-body">
        <div class="field" style="margin-bottom:12px"><label>域名 *</label><input class="input" v-model="leDomain" placeholder="app.example.com" /></div>
        <div class="field"><label>ACME 邮箱 *</label><input class="input" v-model="leEmail" placeholder="you@example.com（留空使用设置中的邮箱）" /></div>
        <div class="alert-banner info" style="margin-top:12px">
          <Icon name="info" :size="15" />
          <div>使用 HTTP-01 验证：请确保域名已解析到本机，且公网 80 端口可访问并转发至网关 HTTP 端口。签发后会在到期前 30 天自动续期。</div>
        </div>
      </div>
      <div class="modal-foot">
        <button class="btn btn-ghost" @click="showLE = false">取消</button>
        <button class="btn btn-primary" :disabled="busy === 'le'" @click="issueLE">{{ busy === 'le' ? '签发中…' : '开始签发' }}</button>
      </div>
    </div>
  </div>
</template>
