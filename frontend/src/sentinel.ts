import { onScopeDispose, reactive, ref, watch } from 'vue'
import { load, type History, type Range, type Service } from './api'

/** The state of all services, kept up to date by the server. */
export function useSentinel() {
  const services = ref<Service[]>([])
  const histories = reactive(new Map<number, History>())
  const range = ref<Range>('24h')
  const connected = ref(false)
  const loaded = ref(false)

  async function loadHistory(id: number) {
    const wanted = range.value
    try {
      const h = await load<History>(`services/${id}/history?range=${wanted}`)
      if (range.value === wanted) histories.set(id, h) // the range may have changed meanwhile
    } catch {
      // The tape stays as it was; the next round tries again.
    }
  }
  const loadHistories = () => Promise.all(services.value.map((s) => loadHistory(s.id)))

  async function loadAll() {
    try {
      services.value = (await load<{ services: Service[] }>('services')).services
      loaded.value = true
      await loadHistories()
    } catch {
      connected.value = false
    }
  }

  // The browser connects again by itself. What happened in between was missed,
  // so everything is loaded with every connection.
  const events = new EventSource('api/events')
  events.onopen = () => {
    connected.value = true
    void loadAll()
  }
  events.onerror = () => (connected.value = false)
  events.addEventListener('service', (e) => {
    const s = JSON.parse((e as MessageEvent<string>).data) as Service
    const i = services.value.findIndex((x) => x.id === s.id)
    if (i < 0) return
    const changed = services.value[i]!.status !== s.status
    services.value[i] = s
    if (changed) void loadHistory(s.id)
  })
  const timer = setInterval(() => connected.value && void loadHistories(), 60_000)
  watch(range, () => {
    histories.clear()
    void loadHistories()
  })
  onScopeDispose(() => {
    events.close()
    clearInterval(timer)
  })
  return { services, histories, range, connected, loaded }
}
