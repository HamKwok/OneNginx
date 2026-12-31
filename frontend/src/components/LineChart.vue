<script setup>
import { computed, ref } from 'vue'

const props = defineProps({
  series: { type: Array, default: () => [] },
  labels: { type: Array, default: () => [] },
  height: { type: Number, default: 150 },
  unit: { type: String, default: '%' },
  max: { type: Number, default: 0 },
  min: { type: Number, default: 0 },
  format: { type: Function, default: null },
  area: { type: Boolean, default: true },
  showAxis: { type: Boolean, default: true }
})

let seq = 0
const uid = 'chart' + Math.random().toString(36).slice(2, 9) + (++seq)
const hover = ref(null)
const W = 640
const H = computed(() => props.height)
const padL = computed(() => (props.showAxis ? 40 : 4))
const padR = 8
const padT = 10
const padB = computed(() => (props.labels.length ? 20 : 6))

const length = computed(() => {
  let n = 0
  props.series.forEach(s => { n = Math.max(n, s.values?.length || 0) })
  return n
})

const maxValue = computed(() => {
  if (props.max > 0) return props.max
  let m = 0
  props.series.forEach(s => (s.values || []).forEach(v => { if (Number(v) > m) m = Number(v) }))
  if (m <= 0) return 100
  if (props.unit === '%') return Math.max(10, Math.ceil(m / 10) * 10)
  const mag = Math.pow(10, Math.floor(Math.log10(m)))
  const nice = Math.ceil(m / (mag / 2)) * (mag / 2)
  return nice || m * 1.2
})

const plotW = computed(() => W - padL.value - padR)
const plotH = computed(() => H.value - padT - padB.value)

function xAt(i, n) {
  if (n <= 1) return padL.value + plotW.value / 2
  return padL.value + (i / (n - 1)) * plotW.value
}
function yAt(v) {
  const span = maxValue.value - props.min || 1
  const ratio = Math.min(1, Math.max(0, (Number(v) - props.min) / span))
  return padT + plotH.value - ratio * plotH.value
}
function fmt(v) {
  if (props.format) return props.format(v)
  if (props.unit === '%') return (Number(v) || 0).toFixed(0) + '%'
  return String(v)
}

const paths = computed(() => {
  const n = length.value
  if (!n) return []
  return props.series.map((s, idx) => {
    const vals = s.values || []
    const start = n - vals.length
    const pts = vals.map((v, i) => [xAt(start + i, n), yAt(v)])
    const line = pts.map((p, i) => `${i === 0 ? 'M' : 'L'}${p[0].toFixed(1)},${p[1].toFixed(1)}`).join(' ')
    let areaPath = ''
    if (props.area && pts.length > 1) {
      const base = padT + plotH.value
      areaPath = `${line} L${pts[pts.length - 1][0].toFixed(1)},${base} L${pts[0][0].toFixed(1)},${base} Z`
    }
    return { idx, line, areaPath, color: s.color || ['#3b82f6', '#06b6d4', '#f59e0b', '#8b5cf6'][idx % 4] }
  })
})

const yTicks = computed(() => {
  const ticks = []
  for (let i = 0; i <= 4; i++) {
    const v = props.min + ((maxValue.value - props.min) * i) / 4
    ticks.push({ v, y: yAt(v) })
  }
  return ticks
})

const xTicks = computed(() => {
  const labels = props.labels
  const n = length.value
  if (!labels.length || !n) return []
  const pick = [0, Math.floor((n - 1) / 2), n - 1]
  const out = []
  pick.forEach((i, k) => {
    if (i < 0 || i >= labels.length) return
    if (out.some(o => o.i === i)) return
    out.push({ i, label: labels[i], x: xAt(i, n), anchor: k === 0 ? 'start' : (k === 2 ? 'end' : 'middle') })
  })
  return out
})

function onMove(ev) {
  const n = length.value
  if (!n) return
  const rect = ev.currentTarget.getBoundingClientRect()
  const x = ((ev.clientX - rect.left) / rect.width) * W
  const ratio = (x - padL.value) / plotW.value
  const idx = Math.max(0, Math.min(n - 1, Math.round(ratio * (n - 1))))
  const items = props.series.map(s => {
    const vals = s.values || []
    const start = n - vals.length
    const v = idx >= start ? vals[idx - start] : null
    return { name: s.name, color: s.color, value: v }
  })
  hover.value = { idx, x: xAt(idx, n), items, label: props.labels[idx] || '' }
}
</script>

<template>
  <div class="chart-wrap" :style="{ height: H + 'px' }">
    <svg class="chart-svg" :viewBox="`0 0 ${W} ${H}`" :style="{ height: H + 'px' }"
         preserveAspectRatio="none" @mousemove="onMove" @mouseleave="hover = null">
      <defs>
        <linearGradient v-for="p in paths" :key="p.idx" :id="`${uid}-${p.idx}`" x1="0" y1="0" x2="0" y2="1">
          <stop offset="0%" :stop-color="p.color" stop-opacity="0.26" />
          <stop offset="100%" :stop-color="p.color" stop-opacity="0.01" />
        </linearGradient>
      </defs>
      <g v-if="showAxis">
        <line v-for="t in yTicks" :key="t.y" :x1="padL" :x2="W - padR" :y1="t.y" :y2="t.y"
              stroke="var(--border)" stroke-dasharray="3 4" stroke-width="1" />
        <text v-for="t in yTicks" :key="'l' + t.y" :x="padL - 6" :y="t.y + 3.5" text-anchor="end"
              font-size="9.5" fill="var(--faint)" font-family="var(--mono)">{{ fmt(t.v) }}</text>
      </g>
      <template v-for="p in paths" :key="p.idx">
        <path v-if="area && p.areaPath" :d="p.areaPath" :fill="`url(#${uid}-${p.idx})`" />
        <path :d="p.line" fill="none" :stroke="p.color" stroke-width="1.8" stroke-linejoin="round" stroke-linecap="round" vector-effect="non-scaling-stroke" />
      </template>
      <g v-for="t in xTicks" :key="'x' + t.i">
        <text :x="t.x" :y="H - 4" :text-anchor="t.anchor" font-size="9.5" fill="var(--faint)" font-family="var(--mono)">{{ t.label }}</text>
      </g>
      <template v-if="hover">
        <line :x1="hover.x" :x2="hover.x" :y1="padT" :y2="padT + plotH" stroke="var(--muted)" stroke-width="1" stroke-dasharray="3 3" vector-effect="non-scaling-stroke" />
        <template v-for="(it, i) in hover.items" :key="i">
          <circle v-if="it.value !== null" :cx="hover.x" :cy="yAt(it.value)" r="3.2" :fill="it.color" stroke="var(--surface)" stroke-width="1.5" vector-effect="non-scaling-stroke" />
        </template>
      </template>
    </svg>
    <div v-if="hover" class="chart-tip" :style="{ left: `${(hover.x / W) * 100}%`, top: '10px' }">
      <div v-if="hover.label" class="faint" style="margin-bottom:2px">{{ hover.label }}</div>
      <div v-for="(it, i) in hover.items" :key="i">
        <span class="legend-dot" :style="{ background: it.color }"></span>{{ it.name }}：
        <b>{{ it.value === null ? '—' : (format ? format(it.value) : fmt(it.value)) }}</b>
      </div>
    </div>
  </div>
</template>
