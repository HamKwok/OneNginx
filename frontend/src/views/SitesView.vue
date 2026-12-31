<script setup>
import { ref, computed, onMounted, onUnmounted, inject, watch } from 'vue'
import { get, post, put, del } from '../api'
import { onEvent } from '../events'
import { formatBytes, pct, fmtNum, timeAgo, typeLabel, typeTag, typeIcon, isDynamicType, siteStatus, healthMeta, debounce } from '../utils'
import Icon from '../components/Icon.vue'
import SiteEditor from '../components/SiteEditor.vue'
import SiteDetailDrawer from '../components/SiteDetailDrawer.vue'

const props = defineProps({ mode: { type: String, default: 'sites' } })
const toast = inject('toast')
const navigate = inject('navigate')
const proxyDraft = inject('proxyDraft')
const refreshTick = inject('refreshTick')

const allSites = ref([])
const loading = ref(true)
const search = ref('')
const typeFilter = ref('all')
const statusFilter = ref('all')
const page = ref(1)
const pageSize = 10

const showEditor = ref(false)
const editor = ref(null)
const saving = ref(false)
const showArchive = ref(false)
const showFolder = ref(false)
const detail = ref(null)
const busy = ref(false)
const iconBusy = ref('')
const archiveFile = ref(null)
const archiveName = ref('')
const folderFiles = ref([])
const folderSiteId = ref('')

let offEvent = null

const isProxies = computed(() => props.mode === 'proxies')
const scoped = computed(() => isProxies.value
  ? allSites.value.filter(s => s.type === 'proxy' || s.type === 'redirect')
  : allSites.value.filter(s => !['proxy', 'redirect'].includes(s.type)))

const typeOptions = computed(() => isProxies.value
  ? [{ value: 'all', label: '全部' }, { value: 'proxy', label: '反向代理' }, { value: 'redirect', label: '重定向' }]
  : [{ value: 'all', label: '全部' }, { value: 'static', label: '静态' }, { value: 'python', label: 'Python' }, { value: 'nodejs', label: 'Node.js' }, { value: 'cpp', label: 'C++' }])

const filtered = computed(() => {
  const q = search.value.trim().toLowerCase()
  return scoped.value.filter(s => {
    if (typeFilter.value !== 'all' && s.type !== typeFilter.value) return false
    if (statusFilter.value === 'running' && !(s.enabled && s.status !== 'error')) return false
    if (statusFilter.value === 'stopped' && s.enabled) return false
    if (statusFilter.value === 'error' && !(s.enabled && s.status === 'error')) return false
    if (q) {
      const hay = [s.name, s.id, s.site_dir, s.url, ...(s.domains || []), s.upstream || ''].join(' ').toLowerCase()
      if (!hay.includes(q)) return false
    }
    return true
  })
})
const totalPages = computed(() => Math.max(1, Math.ceil(filtered.value.length / pageSize)))
const paged = computed(() => {
  if (page.value > totalPages.value) page.value = totalPages.value
  const start = (page.value - 1) * pageSize
  return filtered.value.slice(start, start + pageSize)
})
const pageNumbers = computed(() => {
  const n = totalPages.value
  const cur = page.value
  const out = []
  const from = Math.max(1, Math.min(cur - 2, n - 4))
  const to = Math.min(n, Math.max(cur + 2, 5))
  for (let i = from; i <= to; i++) out.push(i)
  return out
})
watch([search, typeFilter, statusFilter], () => { page.value = 1 })

async function load(quiet = false) {
  if (!quiet && !allSites.value.length) loading.value = true
  try {
    allSites.value = await get('/sites')
    if (detail.value) {
      const fresh = allSites.value.find(s => s.id === detail.value.id)
      detail.value = fresh || null
    }
  } catch (e) { toast(e.message, 'err') } finally { loading.value = false }
}
const reloadSoon = debounce(() => load(true), 300)

onMounted(async () => {
  await load()
  if (isProxies.value && proxyDraft.value) openNew()
  offEvent = onEvent(['sites', 'icons'], reloadSoon)
  document.addEventListener('visibilitychange', onVisible)
})
onUnmounted(() => {
  if (offEvent) offEvent()
  document.removeEventListener('visibilitychange', onVisible)
})
function onVisible() { if (document.visibilityState === 'visible') load(true) }
watch(refreshTick, () => load())

function openNew() {
  editor.value = {
    defaultType: isProxies.value ? 'proxy' : 'static',
    targetSiteID: isProxies.value ? (proxyDraft.value || '') : ''
  }
  proxyDraft.value = null
  showEditor.value = true
}
function openEdit(site) {
  editor.value = { site }
  showEditor.value = true
}
async function saveSite(payload) {
  if (saving.value) return
  saving.value = true
  try {
    const res = payload.id ? await put('/sites/' + payload.id, payload) : await post('/sites', payload)
    if (res.warning) toast('已保存，但请注意：' + res.warning, 'warn')
    else toast(payload.id ? '配置已更新并生效' : '站点已创建并上线')
    showEditor.value = false
    await load(true)
  } catch (e) {
    toast(e.message, 'err')
  } finally {
    saving.value = false
  }
}
async function action(site, act) {
  try {
    await post('/sites/' + site.id + '/action', { action: act })
    toast(act === 'start' ? '已启动' : act === 'stop' ? '已停止' : '已重启')
    await load(true)
  } catch (e) { toast(e.message, 'err') }
}
async function remove(site) {
  if (!confirm(`确定删除「${site.name}」吗？站点文件与图标缓存会一并清理。`)) return
  try {
    await del('/sites/' + site.id + '?remove_files=1')
    toast('已删除')
    if (detail.value?.id === site.id) detail.value = null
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
function addProxyFor(site) {
  proxyDraft.value = site.id
  navigate('proxies')
}
function openFiles(site) {
  navigate('files')
}

function pickArchive(e) {
  archiveFile.value = e.target.files?.[0] || null
  if (archiveFile.value && !archiveName.value) {
    archiveName.value = archiveFile.value.name.replace(/\.(zip|tar\.gz|tgz|tar)$/i, '')
  }
}
function dropArchive(e) {
  archiveFile.value = e.dataTransfer.files?.[0] || null
  if (archiveFile.value && !archiveName.value) {
    archiveName.value = archiveFile.value.name.replace(/\.(zip|tar\.gz|tgz|tar)$/i, '')
  }
}
async function submitArchive() {
  if (!archiveFile.value) { toast('请选择压缩包', 'warn'); return }
  busy.value = true
  const fd = new FormData()
  fd.append('file', archiveFile.value)
  fd.append('name', archiveName.value)
  try {
    const res = await post('/upload/archive', fd)
    const d = res.detection || {}
    let msg = `已解压 ${res.files} 个文件，识别为 ${typeLabel[d.type] || d.type}`
    if (res.warning) toast(msg + '；' + res.warning, 'warn')
    else toast(msg + `，已分配到端口 ${res.site?.port}`)
    showArchive.value = false
    archiveFile.value = null
    archiveName.value = ''
    await load(true)
  } catch (e) { toast(e.message, 'err') } finally { busy.value = false }
}

function pickFolder(e) { folderFiles.value = Array.from(e.target.files || []) }
async function submitFolder() {
  if (!folderFiles.value.length) { toast('请选择文件夹', 'warn'); return }
  busy.value = true
  const fd = new FormData()
  for (const f of folderFiles.value) {
    fd.append('files', f)
    fd.append('paths', f.webkitRelativePath || f.name)
  }
  if (folderSiteId.value) fd.append('site_id', folderSiteId.value)
  try {
    const res = await post('/upload/files', fd)
    toast(`已上传 ${res.uploaded} 个文件${res.detection?.reason ? '，' + res.detection.reason : ''}`)
    showFolder.value = false
    folderFiles.value = []
    await load(true)
  } catch (e) { toast(e.message, 'err') } finally { busy.value = false }
}

</script>

<template>
  <div class="row between wrap gap-8">
    <div class="filters">
      <div class="input-group" style="width:240px">
        <Icon name="search" :size="14" />
        <input class="input input-sm" v-model="search" :placeholder="isProxies ? '搜索名称、域名、上游…' : '搜索名称、地址、目录…'" />
      </div>
      <div class="seg">
        <button v-for="t in typeOptions" :key="t.value" :class="{ active: typeFilter === t.value }" @click="typeFilter = t.value">{{ t.label }}</button>
      </div>
      <select class="select input-sm" style="width:120px" v-model="statusFilter">
        <option value="all">全部状态</option>
        <option value="running">运行中</option>
        <option value="stopped">已停止</option>
        <option value="error">异常</option>
      </select>
    </div>
    <div class="row gap-8 wrap">
      <button class="btn btn-icon" title="刷新列表" @click="load()"><Icon name="refresh" :size="15" :class="{ spin: loading }" /></button>
      <template v-if="!isProxies">
        <button class="btn btn-ghost btn-sm" @click="showFolder = true"><Icon name="folder" :size="14" /> 上传文件夹</button>
        <button class="btn btn-ghost btn-sm" @click="showArchive = true"><Icon name="upload" :size="14" /> 上传压缩包</button>
      </template>
      <button class="btn btn-primary btn-sm" @click="openNew"><Icon name="plus" :size="14" /> {{ isProxies ? '新建规则' : '新建站点' }}</button>
    </div>
  </div>

  <div class="card flush">
    <div v-if="!paged.length && !loading" class="empty">
      <div class="empty-icon"><Icon :name="isProxies ? 'share' : 'layers'" :size="20" /></div>
      <div>{{ filtered.length ? '没有符合筛选条件的记录' : (isProxies ? '还没有反向代理或重定向规则' : '还没有站点，上传一个压缩包或新建站点开始吧') }}</div>
      <div v-if="!filtered.length" class="row gap-8" style="justify-content:center;margin-top:14px">
        <button v-if="!isProxies" class="btn btn-primary btn-sm" @click="showArchive = true"><Icon name="upload" :size="14" /> 上传压缩包</button>
        <button class="btn btn-ghost btn-sm" @click="openNew"><Icon name="plus" :size="14" /> 手动新建</button>
      </div>
    </div>

    <div v-else class="table-wrap">
      <table class="table responsive">
        <thead>
          <tr>
            <th style="width:30%">{{ isProxies ? '名称 / 域名与上游' : '站点 / 访问地址' }}</th>
            <th>类型</th>
            <th>状态</th>
            <template v-if="!isProxies">
              <th>资源 / 访问</th>
              <th>健康</th>
            </template>
            <th v-else>证书 / 启用</th>
            <th style="text-align:right">操作</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="s in paged" :key="s.id" class="clickable" @click="detail = s">
            <td data-label="名称">
              <div class="cell-main">
                <span class="site-icon">
                  <Icon :name="typeIcon[s.type] || 'layers'" :size="14" />
                  <img v-if="s.icon_info?.exists" :src="s.icon_url" alt="" @error="$event.target.remove()" />
                </span>
                <div style="min-width:0">
                  <div class="truncate" style="max-width:280px">{{ s.name }}</div>
                  <a v-if="s.url" class="cell-sub link truncate" style="display:block;max-width:280px" :href="s.url" target="_blank" rel="noopener" @click.stop>{{ s.url }}</a>
                  <div v-else class="cell-sub truncate">{{ s.domains?.join(', ') || '未设置域名' }}</div>
                </div>
              </div>
              <div v-if="s.ipv6_url" class="cell-sub mono" style="margin-left:36px">{{ s.ipv6_url }}</div>
              <div v-if="s.proxies?.length" style="margin-left:36px;margin-top:3px">
                <a v-for="p in s.proxies" :key="p.id" class="cell-sub link" style="display:block;max-width:300px" :href="p.url || '#'" target="_blank" rel="noopener" @click.stop>
                  ↗ {{ p.url || p.domains?.join(', ') }}
                </a>
              </div>
              <div v-if="isProxies && s.type === 'proxy'" class="cell-sub" style="margin-left:36px">上游 {{ s.upstream || '—' }}</div>
              <div v-if="isProxies && s.type === 'redirect'" class="cell-sub" style="margin-left:36px">→ {{ s.redirect_url }} ({{ s.redirect_code }})</div>
            </td>
            <td data-label="类型"><span class="tag" :class="typeTag[s.type]">{{ typeLabel[s.type] || s.type }}</span></td>
            <td data-label="状态">
              <span class="pill" :class="siteStatus(s).cls">{{ siteStatus(s).label }}</span>
              <div v-if="s.status_message" class="cell-sub" style="max-width:200px;color:var(--danger)">{{ s.status_message }}</div>
            </td>
            <template v-if="!isProxies">
              <td data-label="资源 / 访问">
                <template v-if="isDynamicType(s.type)">
                  <div class="row gap-6 wrap">
                    <span class="tag">CPU {{ pct(s.process?.cpu_percent || 0) }}</span>
                    <span class="tag">内存 {{ formatBytes(s.process?.rss || 0) }}</span>
                  </div>
                  <div class="cell-sub">PID {{ s.process?.pid || '—' }} · 端口 {{ s.port }} · 目录 {{ formatBytes(s.disk?.bytes || 0) }}</div>
                </template>
                <template v-else>
                  <div class="cell-sub">目录 {{ formatBytes(s.disk?.bytes || 0) }} · 端口 {{ s.port || '—' }}</div>
                </template>
                <div class="cell-sub">今日 {{ fmtNum(s.stats?.today || 0) }} · 累计 {{ fmtNum(s.stats?.total || 0) }} 次访问</div>
              </td>
              <td data-label="健康"><span class="pill" :class="healthMeta(s).cls">{{ healthMeta(s).label }}</span></td>
            </template>
            <template v-else>
              <td data-label="证书 / 启用">
                <span v-if="s.cert_id" class="tag ok">已配置 HTTPS</span>
                <span v-else class="tag">未配置证书</span>
                <div class="cell-sub">{{ s.force_https ? '强制 HTTPS' : '按协议访问' }}</div>
              </td>
            </template>
            <td data-label="操作">
              <div class="actions" @click.stop>
                <button class="btn-icon" :title="s.enabled ? '停止' : '启动'" @click="action(s, s.enabled ? 'stop' : 'start')">
                  <Icon :name="s.enabled ? 'stop' : 'play'" :size="14" />
                </button>
                <button class="btn-icon" title="重启" @click="action(s, 'restart')"><Icon name="restart" :size="14" /></button>
                <button class="btn-icon" title="刷新网站图标" :disabled="iconBusy === s.id" @click="refreshIcon(s)"><Icon name="refresh" :size="14" :class="{ spin: iconBusy === s.id }" /></button>
                <button v-if="!isProxies" class="btn-icon" title="一键反代" @click="addProxyFor(s)"><Icon name="share" :size="14" /></button>
                <button class="btn btn-ghost btn-xs" @click="openEdit(s)">设置</button>
                <button class="btn-icon" title="删除" style="color:var(--danger)" @click="remove(s)"><Icon name="trash" :size="14" /></button>
              </div>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
    <div v-if="filtered.length" class="pager">
      <span>共 {{ filtered.length }} 条 · 第 {{ page }} / {{ totalPages }} 页</span>
      <div class="pager-btns">
        <button class="btn btn-ghost btn-xs" :disabled="page <= 1" @click="page--"><Icon name="chevronLeft" :size="12" /></button>
        <button v-for="n in pageNumbers" :key="n" class="btn btn-xs" :class="n === page ? 'btn-primary' : 'btn-ghost'" @click="page = n">{{ n }}</button>
        <button class="btn btn-ghost btn-xs" :disabled="page >= totalPages" @click="page++"><Icon name="chevronRight" :size="12" /></button>
      </div>
    </div>
  </div>

  <SiteDetailDrawer v-if="detail" :site="detail" @close="detail = null" @edit="(s) => { detail = null; openEdit(s) }" @changed="load(true)" />

  <SiteEditor v-if="showEditor" v-bind="editor" :sites="allSites" :saving="saving" @close="showEditor = false" @save="saveSite" />

  <div v-if="showArchive" class="modal-mask" @click.self="showArchive = false">
    <div class="modal sm">
      <div class="modal-head"><h3>上传打包文件</h3><button class="btn-icon" @click="showArchive = false"><Icon name="close" /></button></div>
      <div class="modal-body">
        <label class="dropzone" @dragover.prevent @drop.prevent="dropArchive">
          <input type="file" accept=".zip,.tar.gz,.tgz,.tar" style="display:none" @change="pickArchive" />
          <Icon name="upload" :size="24" style="color:var(--accent)" />
          <div style="margin-top:8px"><b>{{ archiveFile ? archiveFile.name : '点击选择或拖拽压缩包到这里' }}</b></div>
          <div class="hint small muted" style="margin-top:4px">支持 zip / tar.gz / tgz / tar，自动识别静态、Python、Node.js、C++</div>
        </label>
        <div class="field" style="margin-top:14px">
          <label>站点名称</label>
          <input class="input" v-model="archiveName" placeholder="留空则使用文件名" />
        </div>
      </div>
      <div class="modal-foot">
        <button class="btn btn-ghost" @click="showArchive = false">取消</button>
        <button class="btn btn-primary" :disabled="busy" @click="submitArchive">{{ busy ? '解压并启动中…' : '上传并上线' }}</button>
      </div>
    </div>
  </div>

  <div v-if="showFolder" class="modal-mask" @click.self="showFolder = false">
    <div class="modal sm">
      <div class="modal-head"><h3>上传文件夹</h3><button class="btn-icon" @click="showFolder = false"><Icon name="close" /></button></div>
      <div class="modal-body">
        <div class="field" style="margin-bottom:12px">
          <label>选择整个文件夹（保留目录结构）</label>
          <input class="input" type="file" webkitdirectory multiple @change="pickFolder" />
          <span class="hint">已选择 {{ folderFiles.length }} 个文件</span>
        </div>
        <div class="field">
          <label>上传到已有站点（可选）</label>
          <select class="select" v-model="folderSiteId">
            <option value="">创建新站点并分配端口</option>
            <option v-for="s in scoped" :key="s.id" :value="s.id">{{ s.name }}（{{ s.site_dir }}）</option>
          </select>
        </div>
      </div>
      <div class="modal-foot">
        <button class="btn btn-ghost" @click="showFolder = false">取消</button>
        <button class="btn btn-primary" :disabled="busy" @click="submitFolder">{{ busy ? '上传中…' : '开始上传' }}</button>
      </div>
    </div>
  </div>
</template>
