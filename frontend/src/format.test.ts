import { describe, expect, it } from 'vitest'
import type { Container } from './api'
import { formatBytes, formatCPU, formatDuration, formatFileSize, uptimeText, usagePercent } from './format'

const SECOND = 1000
const MINUTE = 60 * SECOND
const HOUR = 60 * MINUTE
const DAY = 24 * HOUR

describe('formatDuration', () => {
  it.each([
    [-5 * SECOND, '<1m'],
    [0, '<1m'],
    [59 * SECOND, '<1m'],
    [MINUTE, '1m'],
    [59 * MINUTE + 59 * SECOND, '59m'],
    [HOUR, '1h 0m'],
    [3 * HOUR + 12 * MINUTE, '3h 12m'],
    [DAY - 1, '23h 59m'],
    [DAY, '1d 0h'],
    [2 * DAY + 4 * HOUR + 30 * MINUTE, '2d 4h'],
  ])('%i ms is %s', (ms, want) => {
    expect(formatDuration(ms)).toBe(want)
  })
})

describe('uptimeText', () => {
  const now = Date.parse('2026-10-01T12:00:00Z')
  const base: Container = {
    id: 'a1',
    name: 'mc',
    image: 'itzg/minecraft-server',
    state: 'running',
    health: null,
    status: 'Up 3 hours',
    startedAt: null,
    finishedAt: null,
    cpuPercent: null,
    memoryBytes: null,
    memoryLimitBytes: null,
    controllable: false,
  }

  it('counts a running container from when it started', () => {
    const c = { ...base, startedAt: '2026-10-01T08:48:00Z', finishedAt: '2026-09-30T00:00:00Z' }
    expect(uptimeText(c, now)).toBe('up 3h 12m')
  })

  it('counts a stopped container from when it stopped', () => {
    const c = { ...base, state: 'exited', startedAt: '2026-09-29T00:00:00Z', finishedAt: '2026-10-01T11:40:00Z' }
    expect(uptimeText(c, now)).toBe('down 20m')
  })

  it('shows a dash when Docker has no time', () => {
    expect(uptimeText({ ...base, state: 'created' }, now)).toBe('—')
    expect(uptimeText({ ...base, startedAt: 'not a date' }, now)).toBe('—')
  })
})

describe('formatCPU', () => {
  it.each([
    [null, '—'],
    [0, '0.0%'],
    [0.006, '<0.1%'],
    [0.356, '0.4%'],
    [12.34, '12.3%'],
    [100, '100.0%'],
  ])('%s is %s', (pct, want) => {
    expect(formatCPU(pct)).toBe(want)
  })
})

describe('formatBytes', () => {
  // The non-trivial values are real readings from the server.
  it.each([
    [null, '—'],
    [500_000, '<1 MiB'],
    [6_348_800, '6 MiB'],
    [38_662_144, '37 MiB'],
    [1024 * 1024 * 1024, '1.0 GiB'],
    [5_418_610_688, '5.0 GiB'],
    [2_000_398_934_016, '1.8 TiB'], // a "2 TB" disk
  ])('%s is %s', (bytes, want) => {
    expect(formatBytes(bytes)).toBe(want)
  })
})

describe('formatFileSize', () => {
  it.each([
    [0, '0 B'],
    [900, '900 B'],
    [2048, '2.0 KiB'],
    [3_670_016, '3.5 MiB'],
    [5_418_610_688, '5.0 GiB'],
  ])('%s is %s', (bytes, want) => {
    expect(formatFileSize(bytes)).toBe(want)
  })
})

describe('usagePercent', () => {
  it('is part of whole as a percentage', () => {
    expect(usagePercent(25, 200)).toBe(12.5)
  })

  it('is 0 when whole is 0', () => {
    expect(usagePercent(5, 0)).toBe(0)
  })
})
