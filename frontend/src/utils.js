export function formatBytes(n, digits = 1) {
  n = Number(n) || 0
  if (n < 1024) return n + ' B'
  const units = ['B', 'KB', 'MB', 'GB', 'TB', 'PB']
  let i = 0
  let v = n
  while (v >= 1024 && i < units.length - 1) { v /= 1024; i++ }
  return v.toFixed(i === 0 ? 0 : digits) + ' ' + units[i]
}

export function formatRate(bytesPerSec) {
  if (!bytesPerSec) return '0 B/s'
  return formatBytes(bytesPerSec, 1) + '/s'
}

export function pct(v, digits = 1) {
  const n = Number(v)
  if (!Number.isFinite(n)) return '0%'
  return n.toFixed(digits) + '%'
}

export function fmtNum(n) {
  return new Intl.NumberFormat('zh-CN').format(Number(n) || 0)
}

export function formatUptime(sec) {
  sec = Math.max(0, Math.floor(Number(sec) || 0))
  if (sec < 60) return sec + ' 秒'
  const d = Math.floor(sec / 86400)
  const h = Math.floor((sec % 86400) / 3600)
  const m = Math.floor((sec % 3600) / 60)
  const parts = []
  if (d) parts.push(d + ' 天')
  if (h) parts.push(h + ' 小时')
  if (m && !d) parts.push(m + ' 分钟')
  return parts.join(' ') || `${sec} 秒`
}

export function timeAgo(value) {
  if (!value) return '—'
  const t = new Date(value).getTime()
  if (!Number.isFinite(t) || t <= 946684800000) return '—'
  const diff = Math.floor((Date.now() - t) / 1000)
  if (diff < 0) return '刚刚'
  if (diff < 10) return '刚刚'
  if (diff < 60) return diff + ' 秒前'
  if (diff < 3600) return Math.floor(diff / 60) + ' 分钟前'
  if (diff < 86400) return Math.floor(diff / 3600) + ' 小时前'
  return Math.floor(diff / 86400) + ' 天前'
}

export function fmtTime(value) {
  if (!value) return '—'
  const d = value instanceof Date ? value : new Date(value)
  if (isNaN(d.getTime())) return '—'
  return d.toLocaleTimeString('zh-CN', { hour12: false })
}

export function fmtDateTime(value) {
  if (!value) return '—'
  const d = value instanceof Date ? value : new Date(value)
  if (isNaN(d.getTime()) || d.getFullYear() < 2000) return '—'
  return d.toLocaleString('zh-CN', { hour12: false })
}

export function shortDate(value) {
  if (!value) return '—'
  const d = new Date(value)
  if (isNaN(d.getTime()) || d.getFullYear() < 2000) return '—'
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`
}

export const typeLabel = { static: '静态站点', python: 'Python', nodejs: 'Node.js', cpp: 'C++', proxy: '反向代理', redirect: '重定向' }
export const typeShort = { static: '静态', python: 'Python', nodejs: 'Node.js', cpp: 'C++', proxy: '反代', redirect: '重定向' }
export const typeTag = { static: 'accent', python: 'warn', nodejs: 'ok', cpp: 'purple', proxy: 'accent', redirect: '' }
export const typeIcon = { static: 'layers', python: 'cpu', nodejs: 'server', cpp: 'terminal', proxy: 'share', redirect: 'arrowRight' }

export function isDynamicType(t) {
  return t === 'python' || t === 'nodejs' || t === 'cpp'
}

export function siteStatus(site) {
  if (!site) return { label: '未知', cls: 'muted' }
  if (!site.enabled) return { label: '已停止', cls: 'muted' }
  if (site.status === 'error') return { label: '异常', cls: 'err' }
  return { label: '运行中', cls: 'ok' }
}

export function healthMeta(site) {
  const h = site?.health
  if (!h || !h.checked_at) return { ok: false, known: false, label: '待检测', cls: 'muted' }
  if (h.ok) return { ok: true, known: true, label: `健康 · ${Math.round(h.latency_ms || 0)}ms`, cls: 'ok' }
  return { ok: false, known: true, label: h.error || `HTTP ${h.status_code}`, cls: 'err' }
}

export function meterCls(v) {
  const n = Number(v) || 0
  if (n >= 90) return 'err'
  if (n >= 75) return 'warn'
  return 'ok'
}

export function progressColor(v) {
  const n = Number(v) || 0
  if (n >= 90) return 'var(--danger)'
  if (n >= 75) return 'var(--warn)'
  return 'var(--accent)'
}

export function daysLeft(value) {
  if (!value) return null
  const t = new Date(value).getTime()
  if (!Number.isFinite(t)) return null
  return Math.ceil((t - Date.now()) / 86400000)
}

export async function copyText(text) {
  try {
    await navigator.clipboard.writeText(text)
    return true
  } catch {
    try {
      const ta = document.createElement('textarea')
      ta.value = text
      ta.style.position = 'fixed'
      ta.style.opacity = '0'
      document.body.appendChild(ta)
      ta.select()
      document.execCommand('copy')
      document.body.removeChild(ta)
      return true
    } catch { return false }
  }
}

export function debounce(fn, wait = 200) {
  let timer = null
  const wrapped = (...args) => {
    clearTimeout(timer)
    timer = setTimeout(() => fn(...args), wait)
  }
  wrapped.cancel = () => clearTimeout(timer)
  return wrapped
}
