import type { History } from './api'

/** A piece of the tape. Position and width are percent of the whole range. */
export interface Segment {
  state: 'up' | 'down' | 'unknown'
  left: number
  width: number
}

/** Turns the timeline into pieces that cover the range completely: what the
 *  server says nothing about is unknown, not up. */
export function segments(h: History): Segment[] {
  const start = Date.parse(h.from)
  const length = Date.parse(h.to) - start
  const out: Segment[] = []
  const add = (state: Segment['state'], from: number, to: number) => {
    if (to > from) out.push({ state, left: ((from - start) / length) * 100, width: ((to - from) / length) * 100 })
  }
  let end = start
  for (const s of h.timeline) {
    const from = Date.parse(s.from)
    const to = Date.parse(s.to)
    add('unknown', end, from)
    add(s.status, from, to)
    end = to
  }
  add('unknown', end, start + length)
  return out
}

/** The latency as an SVG path in a box of 100 by 100, with the slowest point at
 *  the top. The line is interrupted where checks are missing or failed. */
export function latencyPath(h: History): { path: string; max: number } {
  const start = Date.parse(h.from)
  const length = Date.parse(h.to) - start
  const step = h.step_seconds * 1000
  const max = Math.max(1, ...h.points.map((p) => p.latency_avg ?? 0))
  let path = ''
  let before = -Infinity
  for (const p of h.points) {
    if (p.latency_avg === null) continue
    const at = Date.parse(p.at)
    const x = (((at + step / 2 - start) / length) * 100).toFixed(2)
    const y = (100 - (p.latency_avg / max) * 100).toFixed(1)
    // A single point between two gaps is drawn as a dash of its own length.
    path += at - before > step * 1.5 ? `M${x} ${y}h.01` : `L${x} ${y}`
    before = at
  }
  return { path, max }
}

/** What is known about the moment at a fraction (0 to 1) of the range. */
export function valueAt(h: History, fraction: number): { at: Date; state: Segment['state']; latency: number | null } {
  const start = Date.parse(h.from)
  const at = start + fraction * (Date.parse(h.to) - start)
  const state = segments(h).findLast((s) => s.left <= fraction * 100)?.state ?? 'unknown'
  const point = h.points.find((p) => {
    const from = Date.parse(p.at)
    return at >= from && at < from + h.step_seconds * 1000
  })
  return { at: new Date(at), state, latency: point?.latency_avg ?? null }
}

export function duration(seconds: number): string {
  if (seconds < 60) return `${seconds} s`
  const m = Math.floor(seconds / 60)
  if (m < 60) return `${m} min`
  const h = Math.floor(m / 60)
  if (h < 48) return m % 60 ? `${h} h ${m % 60} min` : `${h} h`
  const d = Math.floor(h / 24)
  return h % 24 ? `${d} d ${h % 24} h` : `${d} d`
}

/** Never rounds up to 100: that number means that nothing failed. */
export function percent(p: number | null): string {
  if (p === null) return 'no data'
  if (p === 100) return '100 %'
  return `${(Math.floor(p * 100) / 100).toFixed(2)} %`
}

export function clock(at: string | Date, withDay = true): string {
  return new Intl.DateTimeFormat(undefined, {
    ...(withDay && { day: 'numeric', month: 'short' }),
    hour: '2-digit',
    minute: '2-digit',
    hourCycle: 'h23',
  }).format(new Date(at))
}
