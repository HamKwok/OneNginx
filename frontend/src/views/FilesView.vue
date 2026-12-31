<script setup>
import { ref, computed, onMounted, inject, watch } from 'vue'
import { get, put, post, del } from '../api'
import { formatBytes, fmtDateTime } from '../utils'
import Icon from '../components/Icon.vue'

const toast = inject('toast')
const refreshTick = inject('refreshTick')
const current = ref('')
const items = ref([])
const loading = ref(false)
const editor = ref(null)
const text = ref('')
const saving = ref(false)
const showNewDir = ref(false)
const newDirName = ref('')
const renameTarget = ref(null)
const renameTo = ref('')
const uploadBusy = ref(false)
const uploadInput = ref(null)
const pathInput = ref('')

const crumbs = computed(() => {
  const parts = current.value.split('/').filter(Boolean)
  const out = [{ name: 'data', path: '' }]
  let acc = ''
  parts.forEach(p => { acc = acc ? acc + '/' + p : p; out.push({ name: p, path: acc }) })
  return out
})

async function load(path = current.value) {
  loading.value = true
  try {
    const res = await get('/files?path=' + encodeURIComponent(path || ''))
    current.value = res.path
    pathInput.value = res.path
    items.value = res.items || []
  } catch (e) { toast(e.message, 'err') } finally { loading.value = false }
}
onMounted(() => load(''))
watch(refreshTick, () => load())

function up() {
  const parts = current.value.split('/').filter(Boolean)
  parts.pop()
  load(parts.join('/'))
}
function open(item) {
  if (item.is_dir) load(item.path)
  else edit(item)
}
async function edit(item) {
  try {
    const res = await get('/files/read?path=' + encodeURIComponent(item.path))
    editor.value = item.path
    text.value = res.content
  } catch (e) { toast(e.message, 'err') }
}
async function save() {
  saving.value = true
  try {
    await put('/files/write', { path: editor.value, content: text.value })
    toast('文件已保存')
    editor.value = null
    await load()
  } catch (e) { toast(e.message, 'err') } finally { saving.value = false }
}
async function remove(item) {
  if (!confirm(`确定删除「${item.name}」${item.is_dir ? '及其全部内容' : ''}吗？`)) return
  try {
    await del('/files?path=' + encodeURIComponent(item.path))
    toast('已删除')
    await load()
  } catch (e) { toast(e.message, 'err') }
}
function openRename(item) { renameTarget.value = item; renameTo.value = item.path }
async function submitRename() {
  if (!renameTo.value.trim() || renameTo.value === renameTarget.value.path) { renameTarget.value = null; return }
  try {
    await post('/files/rename', { from: renameTarget.value.path, to: renameTo.value.trim() })
    toast('已重命名')
    renameTarget.value = null
    await load()
  } catch (e) { toast(e.message, 'err') }
}
async function createDir() {
  if (!newDirName.value.trim()) return
  const target = [current.value, newDirName.value.trim()].filter(Boolean).join('/')
  try {
    await post('/files/mkdir', { path: target })
    toast('目录已创建')
    showNewDir.value = false
    newDirName.value = ''
    await load()
  } catch (e) { toast(e.message, 'err') }
}
async function uploadHere(e) {
  const files = Array.from(e.target.files || [])
  if (!files.length) return
  uploadBusy.value = true
  const fd = new FormData()
  for (const f of files) {
    fd.append('files', f)
    fd.append('paths', [current.value, f.name].filter(Boolean).join('/'))
  }
  try {
    const res = await post('/upload/files', fd)
    toast(`已上传 ${res.uploaded} 个文件`)
    await load()
  } catch (err) { toast(err.message, 'err') } finally { uploadBusy.value = false; e.target.value = '' }
}
function fileIcon(item) {
  if (item.is_dir) return 'folder'
  const ext = item.name.split('.').pop()?.toLowerCase()
  if (['png', 'jpg', 'jpeg', 'gif', 'svg', 'webp', 'ico'].includes(ext)) return 'image'
  return 'file'
}
</script>

<template>
  <div class="card">
    <div class="toolbar" style="margin-bottom:12px">
      <div class="row gap-8" style="min-width:0; flex:1">
        <button class="btn btn-ghost btn-sm" :disabled="!current" @click="up"><Icon name="arrowUp" :size="14" /> 上级</button>
        <div class="crumbs">
          <template v-for="(c, i) in crumbs" :key="c.path">
            <button class="crumb" :class="{ active: i === crumbs.length - 1 }" @click="load(c.path)">{{ c.name }}</button>
            <Icon v-if="i < crumbs.length - 1" name="chevronRight" :size="11" style="color:var(--faint)" />
          </template>
        </div>
      </div>
      <div class="row gap-8 wrap">
        <button class="btn btn-icon" title="刷新" @click="load()"><Icon name="refresh" :size="15" :class="{ spin: loading }" /></button>
        <button class="btn btn-ghost btn-sm" @click="showNewDir = true"><Icon name="plus" :size="14" /> 新建目录</button>
        <button class="btn btn-primary btn-sm" :disabled="uploadBusy" @click="uploadInput?.click()">
          <Icon name="upload" :size="14" /> {{ uploadBusy ? '上传中…' : '上传文件' }}
        </button>
        <input ref="uploadInput" type="file" multiple style="display:none" @change="uploadHere" />
      </div>
    </div>

    <div class="row gap-8" style="margin-bottom:14px">
      <div class="input-group" style="flex:1">
        <Icon name="folder" :size="14" />
        <input class="input mono" v-model="pathInput" placeholder="输入目录路径，如 sites/xxx" @keyup.enter="load(pathInput)" />
      </div>
      <button class="btn btn-soft btn-sm" @click="load(pathInput)">打开</button>
    </div>

    <div v-if="!items.length && !loading" class="empty">
      <div class="empty-icon"><Icon name="folder" :size="20" /></div>
      这个目录还是空的
    </div>
    <div v-else class="table-wrap">
      <table class="table responsive">
        <thead><tr><th>名称</th><th>大小</th><th>修改时间</th><th style="text-align:right">操作</th></tr></thead>
        <tbody>
          <tr v-for="it in items" :key="it.path" :class="{ clickable: it.is_dir }" @click="it.is_dir && open(it)">
            <td data-label="名称">
              <div class="cell-main">
                <span class="site-icon" :style="it.is_dir ? 'color:var(--accent);background:var(--accent-soft)' : ''"><Icon :name="fileIcon(it)" :size="14" /></span>
                <span class="truncate" style="max-width:420px">{{ it.name }}</span>
              </div>
            </td>
            <td data-label="大小" class="small muted mono">{{ it.is_dir ? '目录' : formatBytes(it.size) }}</td>
            <td data-label="修改时间" class="small muted">{{ fmtDateTime(it.mod_time) }}</td>
            <td data-label="操作">
              <div class="actions" @click.stop>
                <button v-if="!it.is_dir" class="btn btn-ghost btn-xs" @click="edit(it)"><Icon name="edit" :size="12" /> 编辑</button>
                <button class="btn-icon" title="重命名" @click="openRename(it)"><Icon name="edit" :size="14" /></button>
                <button class="btn-icon" title="删除" style="color:var(--danger)" @click="remove(it)"><Icon name="trash" :size="14" /></button>
              </div>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
  </div>

  <div v-if="showNewDir" class="modal-mask" @click.self="showNewDir = false">
    <div class="modal sm">
      <div class="modal-head"><h3>新建目录</h3><button class="btn-icon" @click="showNewDir = false"><Icon name="close" /></button></div>
      <div class="modal-body">
        <div class="field"><label>目录名</label><input class="input" v-model="newDirName" placeholder="my-folder" @keyup.enter="createDir" /></div>
      </div>
      <div class="modal-foot">
        <button class="btn btn-ghost" @click="showNewDir = false">取消</button>
        <button class="btn btn-primary" @click="createDir">创建</button>
      </div>
    </div>
  </div>

  <div v-if="renameTarget" class="modal-mask" @click.self="renameTarget = null">
    <div class="modal sm">
      <div class="modal-head"><h3>重命名</h3><button class="btn-icon" @click="renameTarget = null"><Icon name="close" /></button></div>
      <div class="modal-body">
        <div class="field"><label>新路径（可包含相对路径）</label><input class="input mono" v-model="renameTo" @keyup.enter="submitRename" /></div>
      </div>
      <div class="modal-foot">
        <button class="btn btn-ghost" @click="renameTarget = null">取消</button>
        <button class="btn btn-primary" @click="submitRename">保存</button>
      </div>
    </div>
  </div>

  <div v-if="editor" class="modal-mask" @click.self="editor = null">
    <div class="modal lg">
      <div class="modal-head">
        <div><h3>编辑文件</h3><div class="small muted mono" style="margin-top:2px">{{ editor }}</div></div>
        <button class="btn-icon" @click="editor = null"><Icon name="close" /></button>
      </div>
      <div class="modal-body">
        <textarea class="textarea mono" v-model="text" style="min-height:52vh"></textarea>
      </div>
      <div class="modal-foot">
        <button class="btn btn-ghost" @click="editor = null">取消</button>
        <button class="btn btn-primary" :disabled="saving" @click="save"><Icon name="check" :size="14" /> {{ saving ? '保存中…' : '保存' }}</button>
      </div>
    </div>
  </div>
</template>

<style scoped>
.crumbs { display: flex; align-items: center; gap: 2px; min-width: 0; overflow-x: auto; padding: 2px 0; }
.crumb { border: 0; background: transparent; padding: 4px 7px; border-radius: 6px; font-size: 12px; color: var(--muted); white-space: nowrap; }
.crumb:hover { background: var(--surface-3); color: var(--text); }
.crumb.active { color: var(--text); font-weight: 600; }
</style>
