import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { createApp, nextTick } from 'vue'
import type { Service } from './api'
import Dashboard from './views/Dashboard.vue'

let stream: { onopen: () => void; onerror: () => void; emit: (s: Partial<Service>) => void }
let answer: Service[]
let root: HTMLElement
let unmount: () => void

const service = (over: Partial<Service>): Service => ({
  id: 1, name: 'Shop', target: 'https://shop.test/', status: 'up', latency_ms: 45, checked_at: null,
  uptime_24h: 99.8, uptime_7d: null, uptime_30d: null, last_incident: null, open_incident: null, ...over,
})
const settle = async () => {
  for (let i = 0; i < 10; i++) await Promise.resolve()
  await nextTick()
}

beforeEach(() => {
  answer = [service({}), service({ id: 2, name: 'Mail' })]
  vi.stubGlobal('EventSource', class {
    onopen = () => {}
    onerror = () => {}
    listeners: ((e: { data: string }) => void)[] = []
    constructor() {
      stream = Object.assign(this, { emit: (s: Partial<Service>) => this.listeners.forEach((f) => f({ data: JSON.stringify(service(s)) })) })
    }
    addEventListener(_: string, f: (e: { data: string }) => void) { this.listeners.push(f) }
    close() {}
  })
  vi.stubGlobal('fetch', async (path: string) => ({
    ok: true,
    json: async () => path === 'api/services'
      ? { services: answer }
      : { from: '2026-03-01T00:00:00Z', to: '2026-03-02T00:00:00Z', step_seconds: 600, points: [], timeline: [] },
  }))
  root = document.createElement('div')
  const app = createApp(Dashboard)
  app.mount(root)
  unmount = () => app.unmount()
})
afterEach(() => { unmount(); vi.unstubAllGlobals() })

const headline = () => root.querySelector('h1')!.textContent

it('follows the events', async () => {
  expect(headline()).toBe('Loading')
  stream.onopen()
  await settle()
  expect(headline()).toBe('All 2 services are up')
  stream.emit({ id: 2, name: 'Mail', status: 'timeout', error: 'no answer within 5s' })
  await settle()
  expect(headline()).toBe('Mail is down')
  expect(root.textContent).toContain('no answer within 5s')
  stream.emit({ status: 'down' })
  await settle()
  expect(headline()).toBe('2 of 2 services are down')
})

it('does not pass off an old state as the current one', async () => {
  stream.onopen()
  await settle()
  expect(root.querySelector('.lost')).toBeNull()
  stream.onerror()
  await settle()
  expect(root.querySelector('.lost')!.textContent).toContain('No connection')
  expect(root.querySelector('.board')!.classList).toContain('stale')
  // Everything that was missed is loaded with the next connection.
  answer = [service({ status: 'down' })]
  stream.onopen()
  await settle()
  expect(headline()).toBe('Shop is down')
  expect(root.querySelector('.lost')).toBeNull()
})

it('does not call a service up that was not checked', async () => {
  answer = [service({ status: 'unknown', latency_ms: null, uptime_24h: null })]
  stream.onopen()
  await settle()
  expect(headline()).toBe('Waiting for one service')
  expect(root.querySelector('.now')!.textContent).toBe('unknown')
  expect(root.querySelector('.uptime')!.textContent).toBe('no data')
})
