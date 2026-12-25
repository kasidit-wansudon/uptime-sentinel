<script setup lang="ts">
import { computed } from 'vue'
import type { History } from '../api'
import { latencyPath, segments } from '../tape'

const props = defineProps<{ history: History | undefined }>()
const pieces = computed(() => (props.history ? segments(props.history) : []))
const latency = computed(() => (props.history ? latencyPath(props.history) : { path: '', max: 0 }))
</script>

<template>
  <div class="tape">
    <svg viewBox="0 0 100 100" preserveAspectRatio="none" aria-hidden="true">
      <path :d="latency.path" vector-effect="non-scaling-stroke" />
    </svg>
    <span v-if="latency.path" class="scale">peak {{ Math.round(latency.max) }} ms</span>
    <div class="track">
      <i v-for="p in pieces" :key="p.left" :class="p.state" :style="{ left: `${p.left}%`, width: `${p.width}%` }"></i>
    </div>
  </div>
</template>

<style scoped>
.tape { position: relative; height: 3.5rem; }
svg { position: absolute; inset: 0 0 1rem; width: 100%; height: 2.25rem; overflow: visible; }
path { fill: none; stroke: var(--line); stroke-width: 1.25; stroke-linejoin: round; stroke-linecap: round; }
.scale { position: absolute; right: 0; top: -1.1rem; font-size: .75rem; color: var(--dim); }
.track { position: absolute; inset: auto 0 0; height: .75rem; }
/* A minute in a month is far below a pixel: an outage is always at least 3 wide. */
i { position: absolute; top: 0; bottom: 0; }
.up { background: var(--up); }
.down { background: var(--down); min-width: 3px; top: -2.25rem; z-index: 1; }
.unknown { background: repeating-linear-gradient(135deg, var(--gap) 0 2px, transparent 2px 6px); }
</style>
