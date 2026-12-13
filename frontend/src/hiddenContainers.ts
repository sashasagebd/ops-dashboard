// Containers the owner has hidden from the Containers page and the
// Overview's busiest list (the socket proxies, Postgres, Caddy: things that
// are always there and rarely interesting). Kept by name, like the trend
// lines, so a container recreated by a deploy or `compose up` stays hidden.
//
// The list is per browser, in localStorage, like the theme: hiding on the
// laptop doesn't hide on a phone. Hiding is only about what's shown; host
// totals and container counts still include hidden containers.
import { useCallback, useSyncExternalStore } from 'react'

const KEY = 'ops-hidden-containers'

// The parsed list, cached against the raw string it came from, so
// useSyncExternalStore gets the same array back until the stored value
// actually changes (a new array each read would re-render forever).
let cachedRaw: string | null = null
let cached: readonly string[] = []

function read(): readonly string[] {
  let raw: string | null = null
  try {
    raw = localStorage.getItem(KEY)
  } catch {
    // Storage blocked (private windows, site settings): nothing hidden.
  }
  if (raw === cachedRaw) return cached
  cachedRaw = raw
  cached = parse(raw)
  return cached
}

// parse accepts only an array of strings; anything else (an older format, a
// hand edit) reads as nothing hidden rather than breaking the page.
function parse(raw: string | null): readonly string[] {
  if (raw === null) return []
  try {
    const v: unknown = JSON.parse(raw)
    return Array.isArray(v) ? v.filter((x): x is string => typeof x === 'string') : []
  } catch {
    return []
  }
}

const listeners = new Set<() => void>()

function write(names: readonly string[]) {
  try {
    if (names.length === 0) localStorage.removeItem(KEY)
    else localStorage.setItem(KEY, JSON.stringify(names))
  } catch {
    // Not remembered; nothing changes on screen either, since read() goes
    // back to storage. Rare enough not to need a message.
  }
  listeners.forEach((l) => l())
}

function subscribe(listener: () => void) {
  listeners.add(listener)
  // Another tab changed it: the browser fires "storage" in every other tab.
  const onStorage = (e: StorageEvent) => {
    if (e.key === KEY || e.key === null) listener()
  }
  window.addEventListener('storage', onStorage)
  return () => {
    listeners.delete(listener)
    window.removeEventListener('storage', onStorage)
  }
}

// useHiddenContainers is the hidden list and the two ways to change it. Every
// component using it re-renders when it changes, in this tab or another.
export function useHiddenContainers() {
  const hidden = useSyncExternalStore(subscribe, read)
  const hide = useCallback((name: string) => {
    const now = read()
    if (!now.includes(name)) write([...now, name].sort())
  }, [])
  const unhide = useCallback((name: string) => {
    write(read().filter((n) => n !== name))
  }, [])
  return { hidden, hide, unhide }
}
