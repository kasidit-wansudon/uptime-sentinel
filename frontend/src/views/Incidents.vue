<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { load, type Incident } from '../api'
import { clock, duration } from '../tape'

const page = 50
const incidents = ref<Incident[]>([])
const more = ref(false)
const state = ref<'loading' | 'ready' | 'failed'>('loading')
const details = reactive(new Map<number, Incident>())

async function next() {
  state.value = 'loading'
  try {
    const before = incidents.value.at(-1)?.id
    const got = (await load<{ incidents: Incident[] }>(`incidents?limit=${page}${before ? `&before=${before}` : ''}`)).incidents
    incidents.value.push(...got)
    more.value = got.length === page
    state.value = 'ready'
  } catch {
    state.value = 'failed'
  }
}
onMounted(next)

async function open(e: Event, id: number) {
  if ((e.target as HTMLDetailsElement).open && !details.has(id)) {
    try {
      details.set(id, await load<Incident>(`incidents/${id}`))
    } catch {
      // stays on "Loading", a second click tries again
    }
  }
}

function alertText(a: NonNullable<Incident['alerts']>[number]): string {
  const what = `${a.channel}, "${a.kind}"`
  if (a.sent_at) return `${what}: delivered ${clock(a.sent_at)}`
  if (a.attempts) return `${what}: not delivered after ${a.attempts} ${a.attempts === 1 ? 'attempt' : 'attempts'}${a.error ? ` (${a.error})` : ''}`
  return `${what}: not sent`
}
</script>

<template>
  <h1>Incidents</h1>
  <p v-if="state === 'ready' && !incidents.length">None so far.</p>
  <details v-for="i in incidents" :key="i.id" :class="{ open: !i.resolved_at }" @toggle="open($event, i.id)">
    <summary>
      <span class="when">{{ clock(i.started_at) }}</span>
      <span class="what">{{ i.service }}</span>
      <span class="long">{{ i.resolved_at ? duration(i.duration_seconds) : `down for ${duration(i.duration_seconds)}` }}</span>
    </summary>
    <p>{{ i.cause }}</p>
    <p v-if="i.ending === 'unmonitored'">The service was taken out of the configuration while it was down.</p>
    <p v-if="i.resolved_at">Until {{ clock(i.resolved_at) }}.</p>
    <p v-if="!details.get(i.id)">Loading</p>
    <ul v-else-if="details.get(i.id)!.alerts">
      <li v-for="(a, n) in details.get(i.id)!.alerts" :key="n">{{ alertText(a) }}</li>
    </ul>
    <p v-else>No alerts for this service.</p>
  </details>
  <p v-if="state === 'loading'">Loading</p>
  <p v-if="state === 'failed'" class="failed">The incidents could not be loaded.</p>
  <button v-if="state === 'failed' || (state === 'ready' && more)" @click="next">{{ more || state === 'ready' ? 'Older ones' : 'Try again' }}</button>
</template>

<style scoped>
h1 { margin: 0 0 2rem; font-size: clamp(1.75rem, 5vw, 2.75rem); line-height: 1.1; font-weight: 650; letter-spacing: -.025em; }
details { border-top: 1px solid var(--rule); border-left: 3px solid transparent; }
details.open { border-left-color: var(--down); }
summary { display: grid; grid-template-columns: 9rem 1fr auto; gap: .1rem 1rem; padding: .9rem .75rem; cursor: pointer; list-style: none; }
summary::-webkit-details-marker { display: none; }
summary:hover { background: var(--hover); }
.when { color: var(--dim); }
.what { font-weight: 600; overflow-wrap: anywhere; }
.open .long, .failed { color: var(--down-text); }
details p, ul { margin: 0 0 .6rem; padding: 0 .75rem 0 10.75rem; overflow-wrap: anywhere; }
ul { list-style: none; color: var(--dim); }
button { margin-top: 1rem; padding: .6rem 1rem; border: 1px solid var(--ink); border-radius: 0; background: none; color: inherit; font: inherit; cursor: pointer; }
@media (max-width: 40rem) {
  summary { grid-template-columns: 1fr auto; }
  .when { grid-column: 1 / -1; }
  details p, ul { padding-left: .75rem; }
}
</style>
