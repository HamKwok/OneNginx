<script setup>
import { reactive, computed, onMounted, ref } from 'vue'
import { get } from '../api'
import Icon from './Icon.vue'

const props = defineProps({
  site: { type: Object, default: null },
  defaultType: { type: String, default: 'static' },
  sites: { type: Array, default: () => [] },
  targetSiteID: { type: String, default: '' },
  saving: { type: Boolean, default: false }
})
const emit = defineEmits(['save', 'close'])
const certs = ref([])
const errorMsg = ref('')
const domainPrefix = ref('')
const domainSuffix = ref('')

const form = reactive({
  id: '', name: '', type: props.defaultType, enabled: true,
  port: '', site_dir: '', doc_root: '.',
  build_command: '', start_command: '', auto_install_deps: false, env_text: '',
  cert_id: '', force_https: false, spa: false, path_prefix: '',
  target_site_id: props.targetSiteID,
  upstream_scheme: 'http', upstream_host: '', upstream_port: '',
  proxy_headers: '', websocket: true,
  redirect_url: '', redirect_code: 301,
  basic_auth_user: '', basic_auth_pass: '', custom_nginx: '', custom_location: '', description: ''
})

const isProxy = computed(() => form.type === 'proxy' || form.type === 'redirect')
const isProxyRule = computed(() => form.type === 'proxy')
const isDynamic = computed(() => ['python', 'nodejs', 'cpp'].includes(form.type))
const title = computed(() => form.id ? '编辑配置' : (isProxy.value ? (form.type === 'redirect' ? '新建重定向' : '新建反向代理') : '新建站点'))

const locationPlaceholder = `留空使用默认 location。可粘贴完整 location 块，用 {{UPSTREAM}} 代表上游地址，例如：
location / {
    proxy_set_header Host $http_host;
    proxy_set_header X-Forwarded-Scheme $x_forwarded_scheme;
    proxy_set_header X-Forwarded-Proto $x_forwarded_proto;
    proxy_pass {{UPSTREAM}}$request_uri;
}`

function suffixOf(domains) {
  for (const d of domains || []) {
    const clean = String(d).replace(/^\*/, '').trim()
    if (clean.startsWith('.')) return clean
    const i = clean.indexOf('.')
    if (i > 0) return clean.slice(i)
  }
  return ''
}
function onCertChange() {
  const c = certs.value.find(x => x.id === form.cert_id)
  if (c) {
    const s = suffixOf(c.domains)
    if (s) domainSuffix.value = s
    if (c.domains?.length && !domainPrefix.value) {
      const first = c.domains[0].replace(/^\*/, '')
      domainPrefix.value = s ? first.slice(0, first.length - s.length) : first
    }
  }
}
function parseCSV(text) {
  return (text || '').split(/[,，\s]+/).map(s => s.trim()).filter(Boolean)
}
function fullDomains() {
  const sfx = domainSuffix.value.trim()
  const suffix = sfx && !sfx.startsWith('.') ? '.' + sfx : sfx
  return parseCSV(domainPrefix.value).map(part => part.includes('.') ? part : (part + suffix)).filter(Boolean)
}

onMounted(async () => {
  try { certs.value = await get('/certs') } catch { /* ignore */ }
  const s = props.site
  if (s) {
    Object.assign(form, {
      id: s.id, name: s.name, type: s.type, enabled: s.enabled,
      port: s.port || '', site_dir: s.site_dir || '', doc_root: s.doc_root || '.',
      build_command: s.build_command || '', start_command: s.start_command || '',
      auto_install_deps: !!s.auto_install_deps,
      env_text: Object.entries(s.env_vars || {}).map(([k, v]) => `${k}=${v}`).join('\n'),
      cert_id: s.cert_id || '',
      force_https: !!s.force_https, spa: !!s.spa, path_prefix: s.path_prefix || '',
      target_site_id: s.target_site_id || '',
      upstream_scheme: s.upstream_scheme || 'http',
      upstream_host: s.upstream_host || '',
      upstream_port: s.upstream_port || '',
      proxy_headers: Object.entries(s.proxy_headers || {}).map(([k, v]) => `${k}: ${v}`).join('\n'),
      websocket: s.websocket !== false,
      redirect_url: s.redirect_url || '', redirect_code: s.redirect_code || 301,
      basic_auth_user: s.basic_auth_user || '', basic_auth_pass: s.basic_auth_pass || '',
      custom_nginx: s.custom_nginx || '', custom_location: s.custom_location || '',
      description: s.description || ''
    })
    const cert = certs.value.find(c => c.id === s.cert_id)
    const sfx = cert ? suffixOf(cert.domains) : ''
    domainSuffix.value = sfx
    const raw = (s.domains || []).join(', ')
    domainPrefix.value = sfx && raw.endsWith(sfx) ? raw.slice(0, raw.length - sfx.length) : raw
    if (!form.upstream_host && s.upstream) {
      try {
        const u = new URL(s.upstream)
        form.upstream_scheme = u.protocol.replace(':', '')
        form.upstream_host = u.hostname
        form.upstream_port = u.port || (u.protocol === 'https:' ? 443 : 80)
      } catch { /* ignore */ }
    }
  }
  if (form.target_site_id && !form.upstream_host) {
    const target = props.sites.find(x => x.id === form.target_site_id)
    if (target) {
      form.upstream_scheme = 'http'
      form.upstream_host = '127.0.0.1'
      form.upstream_port = target.port
    }
  }
})

function onTargetChange() {
  const target = props.sites.find(x => x.id === form.target_site_id)
  if (target) {
    form.upstream_scheme = 'http'
    form.upstream_host = '127.0.0.1'
    form.upstream_port = target.port
  }
}
function onUpstreamInput() {
  if (form.upstream_host && form.upstream_host !== '127.0.0.1') form.target_site_id = ''
}
function onSchemeChange() {
  if (form.upstream_port === 80 || form.upstream_port === 443 || !form.upstream_port) {
    form.upstream_port = form.upstream_scheme === 'https' ? 443 : 80
  }
}
function parseKV(text, sep) {
  const out = {}
  for (const line of (text || '').split('\n')) {
    const idx = line.indexOf(sep)
    if (idx > 0) {
      const k = line.slice(0, idx).trim()
      const v = line.slice(idx + sep.length).trim()
      if (k) out[k] = v
    }
  }
  return out
}
function submit() {
  errorMsg.value = ''
  if (!form.name.trim()) { errorMsg.value = '请填写站点名称'; return }
  const domains = fullDomains()
  if (isProxyRule.value && !domains.length) { errorMsg.value = '反向代理至少需要填写一个域名'; return }
  if (form.type === 'redirect' && !form.redirect_url.trim()) { errorMsg.value = '请填写重定向目标地址'; return }
  if (isProxyRule.value && !form.upstream_host.trim()) { errorMsg.value = '请填写上游 IP 或域名'; return }
  const host = form.upstream_host.trim()
  const scheme = form.upstream_scheme === 'https' ? 'https' : 'http'
  const port = Number(form.upstream_port) || (scheme === 'https' ? 443 : 80)
  emit('save', {
    id: form.id, name: form.name.trim(), type: form.type, enabled: form.enabled,
    port: form.port ? Number(form.port) : 0,
    site_dir: form.site_dir.trim(), doc_root: form.doc_root.trim() || '.',
    build_command: form.build_command.trim(), start_command: form.start_command.trim(),
    auto_install_deps: form.auto_install_deps, env_vars: parseKV(form.env_text, '='),
    domains, cert_id: form.cert_id,
    force_https: form.force_https, spa: form.spa, path_prefix: form.path_prefix.trim(),
    target_site_id: form.target_site_id,
    upstream_scheme: scheme, upstream_host: host, upstream_port: port,
    upstream: host ? `${scheme}://${host}:${port}` : '',
    proxy_headers: parseKV(form.proxy_headers, ':'), websocket: form.websocket,
    redirect_url: form.redirect_url.trim(), redirect_code: Number(form.redirect_code) || 301,
    basic_auth_user: form.basic_auth_user.trim(), basic_auth_pass: form.basic_auth_pass,
    custom_nginx: form.custom_nginx, custom_location: form.custom_location,
    description: form.description
  })
}
</script>

<template>
  <div class="modal-mask" @click.self="emit('close')">
    <div class="modal lg">
      <div class="modal-head">
        <div>
          <h3>{{ title }}</h3>
          <div class="small muted" style="margin-top:2px">保存后自动校验并热重载 Nginx，失败会自动回滚</div>
        </div>
        <button class="btn-icon" @click="emit('close')"><Icon name="close" /></button>
      </div>

      <div class="modal-body">
        <div class="section-title">基本信息</div>
        <div class="form-grid">
          <div class="field">
            <label>名称 *</label>
            <input class="input" v-model="form.name" placeholder="例如：我的 AI 小工具" />
          </div>
          <div class="field">
            <label>类型</label>
            <select class="select" v-model="form.type">
              <optgroup label="站点">
                <option value="static">静态网页</option>
                <option value="python">Python 应用</option>
                <option value="nodejs">Node.js 应用</option>
                <option value="cpp">C++ 应用</option>
              </optgroup>
              <optgroup label="域名规则">
                <option value="proxy">反向代理</option>
                <option value="redirect">重定向</option>
              </optgroup>
            </select>
          </div>
          <div class="field">
            <label>描述（可选）</label>
            <input class="input" v-model="form.description" placeholder="备注用途，便于识别" />
          </div>
          <div class="field" style="justify-content:flex-end">
            <label class="check" style="height:34px"><input type="checkbox" v-model="form.enabled" /> 启用此{{ isProxy ? '规则' : '站点' }}</label>
          </div>
        </div>

        <template v-if="!isProxy">
          <div class="section-title" style="margin-top:18px">站点设置</div>
          <div class="form-grid">
            <div class="field">
              <label>服务端口</label>
              <input class="input" type="number" min="1024" max="65535" v-model="form.port" placeholder="留空自动分配" />
              <span class="hint">站点通过 局域网 IP:端口 直接访问；留空由平台从端口池自动分配</span>
            </div>
            <div class="field">
              <label>站点目录</label>
              <input class="input" v-model="form.site_dir" placeholder="留空自动创建 sites/<id>" />
              <span class="hint">相对路径基于数据目录，也可填写绝对路径</span>
            </div>
            <div class="field">
              <label>运行子目录</label>
              <input class="input" v-model="form.doc_root" placeholder="." />
            </div>
            <div v-if="form.type === 'static'" class="field" style="justify-content:flex-end">
              <label class="check" style="height:34px"><input type="checkbox" v-model="form.spa" /> 单页应用模式（未命中文件时回退 index.html）</label>
            </div>
          </div>

          <template v-if="isDynamic">
            <div class="section-title" style="margin-top:18px">运行设置</div>
            <div class="field">
              <label>自定义启动指令</label>
              <input class="input mono" v-model="form.start_command" placeholder="例如 uvicorn main:app --host 127.0.0.1 --port {{PORT}}" />
              <span class="hint">用 <span v-pre>{{PORT}}</span> 代表平台分配的本地端口，平台自动注入 PORT / HOST / SITE_DIR / ONENGINX_DATA_DIR 等环境变量；如需自定义数据目录，请在下方环境变量中显式设置 DATA_DIR（相对路径基于站点目录）</span>
            </div>
            <div class="field" style="margin-top:12px">
              <label>构建 / 安装依赖指令（可选）</label>
              <input class="input mono" v-model="form.build_command" placeholder="例如 npm install 或 g++ -O2 -std=c++17 -o app *.cpp" />
            </div>
            <label class="check" style="margin:10px 0"><input type="checkbox" v-model="form.auto_install_deps" /> 启动前执行构建指令（日志见 build.log，失败会阻止启动）</label>
            <div class="field">
              <label>环境变量（每行 KEY=VALUE）</label>
              <textarea class="textarea mono" v-model="form.env_text" placeholder="OPENAI_API_KEY=sk-..." style="min-height:72px"></textarea>
            </div>
          </template>
        </template>

        <template v-else>
          <div class="section-title" style="margin-top:18px">域名与 HTTPS</div>
          <div class="form-grid">
            <div class="field">
              <label>SSL 证书（选择后自动补全后缀）</label>
              <select class="select" v-model="form.cert_id" @change="onCertChange">
                <option value="">不使用 HTTPS</option>
                <option v-for="c in certs" :key="c.id" :value="c.id">{{ c.name }} ({{ c.source }})</option>
              </select>
            </div>
            <div class="field">
              <label>路径前缀（可选）</label>
              <input class="input" v-model="form.path_prefix" placeholder="留空为 /" />
            </div>
            <div class="field">
              <label>域名前缀（二级/三级均可，多个用逗号分隔）</label>
              <input class="input" v-model="domainPrefix" placeholder="如 app 或 a.example.com, b.example.com" />
            </div>
            <div class="field">
              <label>域名后缀</label>
              <input class="input" v-model="domainSuffix" placeholder=".example.com" />
            </div>
          </div>
          <div v-if="fullDomains().length" class="hint" style="margin-top:8px">
            实际绑定域名：<b class="mono">{{ fullDomains().join(', ') }}</b>
          </div>
          <label class="check" style="margin-top:10px"><input type="checkbox" v-model="form.force_https" /> 强制 HTTP 跳转 HTTPS（需已选择证书）</label>

          <template v-if="form.type === 'proxy'">
            <div class="section-title" style="margin-top:18px">上游设置</div>
            <div class="field" style="margin-bottom:12px">
              <label>快捷关联已有站点（可选）</label>
              <select class="select" v-model="form.target_site_id" @change="onTargetChange">
                <option value="">手动填写上游</option>
                <option v-for="s in sites.filter(x => ['static','python','nodejs','cpp'].includes(x.type))" :key="s.id" :value="s.id">{{ s.name }}（端口 {{ s.port }}）</option>
              </select>
            </div>
            <div class="form-grid" style="grid-template-columns: 110px 1fr 120px">
              <div class="field">
                <label>协议</label>
                <select class="select" v-model="form.upstream_scheme" @change="onSchemeChange">
                  <option value="http">http</option>
                  <option value="https">https</option>
                </select>
              </div>
              <div class="field">
                <label>上游 IP 或域名 *</label>
                <input class="input" v-model="form.upstream_host" @input="onUpstreamInput" placeholder="127.0.0.1 或 backend.local" />
              </div>
              <div class="field">
                <label>端口</label>
                <input class="input" type="number" min="1" max="65535" v-model="form.upstream_port" placeholder="80 / 443" />
              </div>
            </div>
            <label class="check" style="margin-top:10px"><input type="checkbox" v-model="form.websocket" /> 允许 WebSocket 升级</label>
            <div class="field" style="margin-top:12px">
              <label>附加请求头（每行 Header: Value）</label>
              <textarea class="textarea mono" v-model="form.proxy_headers" style="min-height:60px" placeholder="X-Custom-Header: value"></textarea>
            </div>
            <div class="field" style="margin-top:12px">
              <label>自定义路径规则（location 块，可选；填写后替换默认 location）</label>
              <textarea class="textarea mono" v-model="form.custom_location" :placeholder="locationPlaceholder" style="min-height:110px"></textarea>
              <span class="hint">支持 <span v-pre>{{UPSTREAM}}</span> 占位符，以及 $connection_upgrade、$x_forwarded_scheme、$x_forwarded_proto 等变量</span>
            </div>
          </template>

          <template v-if="form.type === 'redirect'">
            <div class="section-title" style="margin-top:18px">重定向</div>
            <div class="form-grid" style="grid-template-columns: 1fr 150px">
              <div class="field">
                <label>目标地址 *</label>
                <input class="input" v-model="form.redirect_url" placeholder="https://example.com" />
              </div>
              <div class="field">
                <label>状态码</label>
                <select class="select" v-model.number="form.redirect_code">
                  <option :value="301">301 永久</option>
                  <option :value="302">302 临时</option>
                  <option :value="307">307</option>
                  <option :value="308">308</option>
                </select>
              </div>
            </div>
          </template>
        </template>

        <div class="section-title" style="margin-top:18px">访问控制与高级</div>
        <div class="form-grid">
          <div class="field">
            <label>Basic Auth 用户名（可选）</label>
            <input class="input" v-model="form.basic_auth_user" autocomplete="off" />
          </div>
          <div class="field">
            <label>Basic Auth 密码</label>
            <input class="input" type="password" v-model="form.basic_auth_pass" autocomplete="new-password" />
          </div>
        </div>
        <div class="field" style="margin-top:12px">
          <label>自定义 Nginx 片段（插入到 server 块内）</label>
          <textarea class="textarea mono" v-model="form.custom_nginx" placeholder="add_header X-Frame-Options SAMEORIGIN always;" style="min-height:60px"></textarea>
        </div>

        <div v-if="errorMsg" class="alert-banner err" style="margin-top:12px"><Icon name="alert" :size="15" /><div>{{ errorMsg }}</div></div>
      </div>

      <div class="modal-foot">
        <button class="btn btn-ghost" @click="emit('close')">取消</button>
        <button class="btn btn-primary" :disabled="saving" @click="submit">
          <Icon :name="saving ? 'refresh' : 'check'" :size="15" :class="{ spin: saving }" /> {{ saving ? '保存中…' : '保存并应用' }}
        </button>
      </div>
    </div>
  </div>
</template>
