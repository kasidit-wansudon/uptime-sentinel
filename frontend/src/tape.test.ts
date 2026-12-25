import { describe, expect, it } from 'vitest'
import type { History } from './api'
import { duration, latencyPath, percent, segments, valueAt } from './tape'

const minute = (m: number) => new Date(Date.UTC(2026, 2, 1, 12, m)).toISOString()

/** 100 minutes in steps of 10; "." up, "x" down, " " no check. */
function history(steps: string, timeline: [status: 'up' | 'down', from: number, to: number][] = []): History {
  return {
    from: minute(0),
    to: minute(100),
    step_seconds: 600,
    points: [...steps].flatMap((c, i) => {
      if (c === ' ') return []
      const latency = c === 'x' ? null : (i + 1) * 10
      return [{ at: minute(i * 10), latency_avg: latency, latency_max: latency, checks: 10, failed: c === 'x' ? 10 : 0 }]
    }),
    timeline: timeline.map(([status, from, to]) => ({ status, from: minute(from), to: minute(to) })),
  }
}

describe('segments', () => {
  it('shows everything the server does not know as unknown', () => {
    const s = segments(history('', [['up', 10, 40], ['down', 40, 45], ['up', 45, 45], ['up', 60, 90]]))
    expect(s.map((x) => `${x.state} ${x.left}+${x.width}`)).toEqual([
      'unknown 0+10', 'up 10+30', 'down 40+5', 'unknown 45+15', 'up 60+30', 'unknown 90+10',
    ])
  })
  it('covers the whole range without data', () => {
    expect(segments(history(''))).toEqual([{ state: 'unknown', left: 0, width: 100 }])
  })
})

describe('latencyPath', () => {
  it('has the slowest point at the top and gaps where nothing is known', () => {
    const { path, max } = latencyPath(history('.. .x....'))
    expect(max).toBe(90)
    expect(path.match(/M/g)).toHaveLength(3)
    expect(path.startsWith('M5.00 88.9')).toBe(true)
    expect(path.endsWith('L85.00 0.0')).toBe(true)
  })
  it('survives a range without a successful check', () => {
    expect(latencyPath(history('xx'))).toEqual({ path: '', max: 1 })
  })
})

describe('valueAt', () => {
  const h = history('..x ......', [['up', 0, 20], ['down', 20, 30], ['up', 40, 100]])
  it.each([
    [0, 'up', 10],
    [0.15, 'up', 20],
    [0.25, 'down', null],
    [0.35, 'unknown', null],
    [0.999, 'up', 100],
  ] as const)('at %f', (f, state, latency) => {
    expect(valueAt(h, f)).toMatchObject({ state, latency })
  })
})

describe('numbers', () => {
  it('never rounds an outage away', () => {
    expect(percent(99.999)).toBe('99.99 %')
    expect(percent(100)).toBe('100 %')
    expect(percent(0)).toBe('0.00 %')
    expect(percent(null)).toBe('no data')
  })
  it.each([[59, '59 s'], [60, '1 min'], [3599, '59 min'], [3600, '1 h'], [5400, '1 h 30 min'], [172800, '2 d'], [180000, '2 d 2 h']])(
    '%i seconds',
    (s, text) => expect(duration(s)).toBe(text),
  )
})
