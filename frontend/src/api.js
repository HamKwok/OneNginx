const TOKEN_KEY = 'onenginx_token'

export function getToken() {
  return localStorage.getItem(TOKEN_KEY) || ''
}
export function setToken(token) {
  if (token) localStorage.setItem(TOKEN_KEY, token)
  else localStorage.removeItem(TOKEN_KEY)
}

export async function api(path, options = {}) {
  const headers = { ...(options.headers || {}) }
  const token = getToken()
  if (token) headers.Authorization = 'Bearer ' + token
  let body = options.body
  if (body && !(body instanceof FormData)) {
    headers['Content-Type'] = 'application/json'
    body = JSON.stringify(body)
  }
  let res
  try {
    res = await fetch('/api' + path, { cache: 'no-store', ...options, headers, body })
  } catch (e) {
    throw new Error('无法连接服务器，请检查网络或服务状态')
  }
  const data = await res.json().catch(() => ({}))
  if (res.status === 401) {
    window.dispatchEvent(new CustomEvent('onenginx:unauthorized'))
  }
  if (!res.ok) throw new Error(data.error || `请求失败 (${res.status})`)
  return data
}

export const get = (path) => api(path)
export const post = (path, body) => api(path, { method: 'POST', body: body ?? {} })
export const put = (path, body) => api(path, { method: 'PUT', body })
export const del = (path) => api(path, { method: 'DELETE' })
