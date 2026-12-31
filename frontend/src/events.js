import { reactive } from 'vue'

export const eventState = reactive({
  connected: false,
  lastEventAt: 0,
  reconnects: 0
})

let source = null
let reconnectTimer = null
let activeToken = ''
const handlers = new Set()

function dispatch(type, data) {
  eventState.lastEventAt = Date.now()
  handlers.forEach((h) => {
    if (h.types.includes('*') || h.types.includes(type)) {
      try { h.cb(type, data) } catch (e) { console.error(e) }
    }
  })
}

export function connectEvents(token) {
  disconnectEvents()
  activeToken = token || ''
  if (!activeToken) return
  open()
}

function open() {
  if (!activeToken) return
  try {
    source = new EventSource('/api/events?token=' + encodeURIComponent(activeToken))
  } catch {
    scheduleReconnect()
    return
  }
  source.addEventListener('hello', () => {
    eventState.connected = true
  })
  source.addEventListener('update', (ev) => {
    try {
      const payload = JSON.parse(ev.data)
      dispatch(payload.type || 'message', payload.data)
    } catch { /* ignore malformed */ }
  })
  source.onerror = () => {
    eventState.connected = false
    if (source) {
      source.close()
      source = null
    }
    scheduleReconnect()
  }
}

function scheduleReconnect() {
  if (reconnectTimer) return
  reconnectTimer = setTimeout(() => {
    reconnectTimer = null
    eventState.reconnects++
    if (activeToken) open()
  }, 3000)
}

export function disconnectEvents() {
  activeToken = ''
  eventState.connected = false
  if (reconnectTimer) {
    clearTimeout(reconnectTimer)
    reconnectTimer = null
  }
  if (source) {
    source.close()
    source = null
  }
}

export function onEvent(types, cb) {
  const set = Array.isArray(types) ? types : [types]
  const handler = { types: set, cb }
  handlers.add(handler)
  return () => handlers.delete(handler)
}
