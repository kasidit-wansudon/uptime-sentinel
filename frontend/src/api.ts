export interface Service {
  id: number
  name: string
  target: string
  status: 'up' | 'down' | 'timeout' | 'unknown'
  latency_ms: number | null
  status_code?: number
  error?: string
  checked_at: string | null
  uptime_24h: number | null
  uptime_7d: number | null
  uptime_30d: number | null
  last_incident: string | null
  open_incident: number | null
}

export interface History {
  from: string
  to: string
  step_seconds: number
  points: { at: string; latency_avg: number | null; latency_max: number | null; checks: number; failed: number }[]
  timeline: { status: 'up' | 'down'; from: string; to: string }[]
}

export interface Incident {
  id: number
  service: string
  started_at: string
  resolved_at: string | null
  duration_seconds: number
  cause: string
  ending?: 'recovered' | 'unmonitored'
  alerts?: { channel: string; kind: 'down' | 'up'; sent_at: string | null; attempts: number; error?: string }[]
}

export type Range = '24h' | '7d' | '30d'

export async function load<T>(path: string): Promise<T> {
  const r = await fetch(`api/${path}`)
  if (!r.ok) throw new Error(`the server answered ${r.status}`)
  return r.json()
}
