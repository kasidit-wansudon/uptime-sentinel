<script setup lang="ts">
import { computed, ref } from 'vue'
import type { Range, Service } from '../api'
import Tape from '../components/Tape.vue'
import { useSentinel } from '../sentinel'
import { clock, percent, valueAt } from '../tape'

const { services, histories, range, connected, loaded } = useSentinel()
const ranges: Range[] = ['24h', '7d', '30d']

const bad = computed(() => services.value.filter((s) => s.status === 'down' || s.status === 'timeout'))
const unknown = computed(() => services.value.filter((s) => s.status === 'unknown').length)
const headline = computed(() => {
  if (!loaded.value) return 'Loading'
  if (bad.value.length === 1) return `${bad.value[0]!.name} is down`
  if (bad.value.length) return `${bad.value.length} of ${services.value.length} services are down`
  if (unknown.value) return `Waiting for ${unknown.value === 1 ? 'one service' : `${unknown.value} services`}`
  return services.value.length === 1 ? 'The service is up' : `All ${services.value.length} services are up`
})

const uptime = (s: Service) => ({ '24h': s.uptime_24h, '7d': s.uptime_7d, '30d': s.uptime_30d })[range.value]

// All tapes share one time axis, and one line across all of them shows the same
// moment everywhere: what broke together stands below each other.
const cursor = ref<number | null>(null)
function point(e: PointerEvent) {
  const box = (e.currentTarget as HTMLElement).getBoundingClientRect()
  const x = (e.clientX - box.left) / box.width
  cursor.value = x >= 0 && x < 1 ? x : null
}
const moment = computed(() => {
  const h = histories.values().next().value
  return cursor.value === null || !h ? null : valueAt(h, cursor.value).at
})
const marks = computed(() => {
  const h = histories.values().next().value
  return h ? [0, 0.25, 0.5, 0.75].map((f) => ({ f, text: clock(valueAt(h, f).at, range.value !== '24h') })) : []
})
/** What stands at the right: the state now, or the one under the line. */
function reading(s: Service): { state: string; text: string } {
  const h = histories.get(s.id)
  const v = cursor.value === null || !h ? { state: s.status, latency: s.latency_ms } : valueAt(h, cursor.value)
  return { state: v.state, text: v.state === 'up' && v.latency !== null ? `${Math.round(v.latency)} ms` : v.state }
}
</script>

<template>
  <section class="top">
    <h1 :class="{ bad: bad.length }">{{ headline }}</h1>
    <p v-if="loaded && !connected" class="lost" role="status">
      No connection to the server. This is the state it had last, not the state now.
    </p>
    <fieldset>
      <legend class="hidden">Time range</legend>
      <label v-for="r in ranges" :key="r"><input v-model="range" type="radio" :value="r" />{{ r }}</label>
    </fieldset>
  </section>

  <div class="board" :class="{ stale: !connected }" @pointermove="point" @pointerdown="point" @pointerleave="cursor = null">
    <div class="axis" aria-hidden="true">
      <span v-for="m in marks" :key="m.f" :style="{ left: `${m.f * 100}%` }">{{ m.text }}</span>
    </div>
    <article v-for="s in services" :key="s.id">
      <div class="head">
        <h2>{{ s.name }}</h2>
        <span class="target">{{ s.target }}</span>
        <span class="now" :class="reading(s).state">{{ reading(s).text }}</span>
      </div>
      <p v-if="s.error" class="error">{{ s.error }}</p>
      <Tape :history="histories.get(s.id)" />
      <p class="uptime">{{ percent(uptime(s)) }}<template v-if="uptime(s) !== null"> up</template></p>
    </article>
    <div v-if="cursor !== null && moment" class="cursor" :style="{ left: `${cursor * 100}%` }" aria-hidden="true">
      <span :class="{ flip: cursor > 0.8 }">{{ clock(moment) }}</span>
    </div>
  </div>
</template>

<style scoped>
.top { display: grid; grid-template-columns: 1fr auto; gap: .5rem 2rem; align-items: end; margin-bottom: 2.5rem; }
h1 { margin: 0; font-size: clamp(1.75rem, 5vw, 2.75rem); line-height: 1.1; font-weight: 650; letter-spacing: -.025em; overflow-wrap: anywhere; }
h1.bad { color: var(--down-text); }
.lost { grid-column: 1; margin: 0; color: var(--down-text); }
fieldset { grid-column: 2; grid-row: 1; display: flex; gap: 1rem; margin: 0; padding: 0; border: 0; }
label { cursor: pointer; padding: .35rem 0; border-bottom: 2px solid transparent; color: var(--dim); }
label:has(:checked) { color: var(--ink); border-color: var(--ink); }
label:has(:focus-visible) { outline: 2px solid var(--up); outline-offset: 3px; }
input { position: absolute; opacity: 0; }
.board { position: relative; touch-action: pan-y; }
.stale { opacity: .55; }
.axis { position: relative; height: 1.5rem; font-size: .8rem; color: var(--dim); }
.axis span { position: absolute; padding-left: .35rem; border-left: 1px solid var(--rule); white-space: nowrap; }
article { padding: 1.1rem 0 1.25rem; border-top: 1px solid var(--rule); }
.head { display: flex; align-items: baseline; gap: .15rem .9rem; margin-bottom: 1.4rem; }
h2 { margin: 0; font-size: 1.1rem; font-weight: 600; overflow-wrap: anywhere; }
.target { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-size: .85rem; color: var(--dim); }
.now { font-weight: 600; white-space: nowrap; }
.now.down, .now.timeout { color: var(--down-text); }
.now.unknown { color: var(--dim); }
.error { margin: -1rem 0 1.4rem; font-size: .9rem; color: var(--down-text); overflow-wrap: anywhere; }
.uptime { margin: .5rem 0 0; font-size: .85rem; color: var(--dim); }
.cursor { position: absolute; top: 0; bottom: 0; width: 1px; background: var(--ink); pointer-events: none; z-index: 2; }
.cursor span { position: absolute; top: -.1rem; left: 0; padding: .1rem .4rem; background: var(--ink); color: var(--bg); font-size: .8rem; white-space: nowrap; }
.cursor .flip { left: auto; right: 0; }
.hidden { position: absolute; width: 1px; height: 1px; overflow: hidden; clip-path: inset(50%); }
@media (max-width: 40rem) {
  .top { grid-template-columns: 1fr; }
  fieldset { grid-column: 1; grid-row: auto; }
  .head { flex-wrap: wrap; }
  .target { order: 3; flex-basis: 100%; }
  h2 { flex: 1; }
}
</style>
