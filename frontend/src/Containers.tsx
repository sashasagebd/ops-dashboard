import { useCallback, useState, type ReactNode } from 'react'
import {
  controlContainer,
  fetchContainers,
  fetchHistory,
  type Container,
  type ContainerAction,
  type ContainerHistory,
  type ContainersResponse,
  type HistoryResponse,
  type HistoryWindow,
} from './api'
import { formatBytes, formatCPU, formatDuration, uptimeText } from './format'
import { useHiddenContainers } from './hiddenContainers'
import { HostSummary } from './HostSummary'
import { seriesMax } from './series'
import { Sparkline } from './Sparkline'
import { ActionError, Card, PageHeader } from './ui'
import { useAction } from './useAction'
import { usePolling, type PollState } from './usePolling'

// Matches the backend's default POLL_INTERVAL; refreshing faster would only
// fetch the same snapshot again.
export const REFRESH_MS = 5000

// If the server's data is older than this, its poller has stopped updating
// even though it says nothing's wrong (e.g. stuck on a hung Docker call).
// Several missed polls, so one slow poll doesn't flash a warning.
const STALE_AFTER_MS = 30_000

// History is kept in 1-minute steps, so fetching it more often than this
// would mostly return the same points. It's a separate, slower poll from the
// live numbers: a day of history is far too much to resend every 5 seconds.
export const HISTORY_REFRESH_MS = 60_000

const WINDOW_LABEL: Record<HistoryWindow, string> = { '1h': 'last hour', '24h': 'last 24 hours' }

// Badge colour per health status. "running" alone only means the process is
// alive; the health badge says whether the app inside is actually working,
// so "unhealthy" is red even though the container is up.
const HEALTH_BADGE = { healthy: 'up', starting: 'warn', unhealthy: 'down' } as const

// How long a container's buttons say "Stopping…" (and so on) at most, if the
// next polls don't show it done: the platform gives a stop a minute or more,
// and a failure shows up as an event instead.
const PENDING_FOR_MS = 3 * 60_000

const PENDING_TEXT: Record<ContainerAction, string> = {
  start: 'Starting…',
  stop: 'Stopping…',
  restart: 'Restarting…',
}

// ContainersPage is the monitoring view: the server and every container.
export function ContainersPage() {
  const state = usePolling(fetchContainers, REFRESH_MS)

  // Changing the period gives usePolling a new fetcher, which restarts its
  // poll straight away; the previous period's lines stay up until then.
  const [period, setPeriod] = useState<HistoryWindow>('1h')
  const fetchWindow = useCallback((signal: AbortSignal) => fetchHistory(period, signal), [period])
  const historyState = usePolling(fetchWindow, HISTORY_REFRESH_MS)
  // History is extra: if it can't load, the page just has no trend lines,
  // rather than an error of its own (the stale banner already covers a
  // server that can't be reached).
  const history = historyState.status === 'ok' ? historyState.data : null

  return (
    <>
      <PageHeader
        title="Containers"
        subtitle="Every container on the server, including stopped ones. Those labelled ops.control=true can be started, stopped and restarted here."
        actions={<WindowToggle value={period} onChange={setPeriod} />}
      />
      <Dashboard state={state} history={history} windowLabel={WINDOW_LABEL[period]} />
    </>
  )
}

// WindowToggle picks how far back the trend lines go.
function WindowToggle({ value, onChange }: { value: HistoryWindow; onChange: (w: HistoryWindow) => void }) {
  return (
    <div className="segmented" role="group" aria-label="Trend period">
      {(['1h', '24h'] as const).map((w) => (
        <button key={w} type="button" aria-pressed={w === value} onClick={() => onChange(w)}>
          {w}
        </button>
      ))}
    </div>
  )
}

type DashboardProps = {
  state: PollState<ContainersResponse>
  history: HistoryResponse | null // null until it has loaded, or if it can't
  windowLabel: string // e.g. "last hour", for the trend lines' names
}

function Dashboard({ state, history, windowLabel }: DashboardProps) {
  const { hidden, hide, unhide } = useHiddenContainers()
  const [showHidden, setShowHidden] = useState(false)

  switch (state.status) {
    case 'loading':
      return <p className="muted">Loading…</p>
    case 'error':
      return (
        <p role="alert" className="error-text">
          Couldn't load containers: {state.message}
        </p>
      )
    case 'ok': {
      // checkedAt is the "now" uptimes and ages are measured against. It's
      // captured when each fetch finishes rather than read during render,
      // which keeps rendering pure and every row consistent with the others.
      const { data, checkedAt } = state
      return (
        <div className="stack">
          {/* Above both sections: it applies to all the data on the page. */}
          <StaleBanner state={state} />
          <HostSummary host={data.host} history={history?.host ?? null} windowLabel={windowLabel} />
          <ContainersCard
            containers={data.containers}
            hidden={hidden}
            showHidden={showHidden}
            onShowHidden={setShowHidden}
            onHide={hide}
            onUnhide={unhide}
            history={history}
            windowLabel={windowLabel}
            checkedAt={checkedAt}
          />
        </div>
      )
    }
  }
}

type ContainersCardProps = {
  containers: Container[]
  hidden: readonly string[] // names, from useHiddenContainers
  showHidden: boolean
  onShowHidden: (show: boolean) => void
  onHide: (name: string) => void
  onUnhide: (name: string) => void
  history: HistoryResponse | null
  windowLabel: string
  checkedAt: number
}

// ContainersCard is the table of containers. Hidden ones are left out unless
// "Show hidden" is on; then they stay in the server's order, dimmed, rather
// than jumping to the end, so turning it on doesn't move the others.
function ContainersCard(p: ContainersCardProps) {
  const isHidden = (c: Container) => p.hidden.includes(c.name)
  // Only names still on the server count: a hidden container since deleted
  // stays in the list (it may come back) but isn't counted or shown.
  const hiddenCount = p.containers.filter(isHidden).length
  const rows = p.showHidden ? p.containers : p.containers.filter((c) => !isHidden(c))

  // The toggle is there only while something is hidden, or while it's on
  // (so the last Unhide doesn't make it vanish under the pointer).
  const toggle =
    hiddenCount > 0 || p.showHidden ? (
      <button type="button" className="small" aria-pressed={p.showHidden} onClick={() => p.onShowHidden(!p.showHidden)}>
        {p.showHidden ? 'Showing hidden' : 'Show hidden'} ({hiddenCount})
      </button>
    ) : undefined

  let body: ReactNode
  if (p.containers.length === 0) body = <p className="muted">No containers.</p>
  else if (rows.length === 0) body = <p className="muted">All {hiddenCount} containers are hidden.</p>
  else
    body = (
      // The wrapper scrolls sideways on narrow screens instead of the
      // whole page.
      <div className="table-scroll">
        <table>
          <thead>
            <tr>
              <th scope="col">Name</th>
              <th scope="col">Image</th>
              <th scope="col">State</th>
              <th scope="col">Uptime</th>
              <th scope="col" className="num">
                CPU
              </th>
              <th scope="col" className="num">
                Memory
              </th>
              <th scope="col">
                <span className="visually-hidden">Actions</span>
              </th>
            </tr>
          </thead>
          <tbody>
            {rows.map((c) => (
              <ContainerRow
                key={c.id}
                container={c}
                hidden={isHidden(c)}
                onHide={p.onHide}
                onUnhide={p.onUnhide}
                // By name, like the history itself, so a container
                // recreated by a deploy keeps its line.
                trend={p.history?.containers[c.name]}
                windowLabel={p.windowLabel}
                checkedAt={p.checkedAt}
              />
            ))}
          </tbody>
        </table>
      </div>
    )

  return (
    <Card title="Containers" action={toggle}>
      {body}
    </Card>
  )
}

type ContainerRowProps = {
  container: Container
  hidden: boolean
  onHide: (name: string) => void
  onUnhide: (name: string) => void
  trend: ContainerHistory | undefined
  windowLabel: string
  checkedAt: number
}

function ContainerRow({ container: c, hidden, onHide, onUnhide, trend, windowLabel, checkedAt }: ContainerRowProps) {
  const hideButton = hidden ? (
    <button type="button" className="small" onClick={() => onUnhide(c.name)} aria-label={`Unhide ${c.name}`}>
      Unhide
    </button>
  ) : (
    <button type="button" className="small" onClick={() => onHide(c.name)} aria-label={`Hide ${c.name}`}>
      Hide
    </button>
  )
  return (
    <tr className={hidden ? 'row-hidden' : undefined}>
      <td className="strong">{c.name}</td>
      <td className="mono muted">{c.image}</td>
      <td>
        <span className="badges">
          <span className={`badge badge-${c.state === 'running' ? 'up' : 'down'}`}>{c.state}</span>
          {c.health !== null && <span className={`badge badge-${HEALTH_BADGE[c.health]}`}>{c.health}</span>}
        </span>
      </td>
      {/* Docker's own status text stays available on hover: it
          includes health ("(healthy)") and exit codes. */}
      <td title={c.status}>{uptimeText(c, checkedAt)}</td>
      <td className="num" title="Share of the whole host's CPU">
        <CPUCell container={c} trend={trend} windowLabel={windowLabel} />
      </td>
      <td className="num">
        <MemoryCell container={c} trend={trend} windowLabel={windowLabel} />
      </td>
      <td>
        {c.controllable ? (
          <ContainerControls container={c} checkedAt={checkedAt}>
            {hideButton}
          </ContainerControls>
        ) : (
          <div className="row-actions">{hideButton}</div>
        )}
      </td>
    </tr>
  )
}

type CellProps = { container: Container; trend: ContainerHistory | undefined; windowLabel: string }

// CPUCell is the live CPU % with its trend line, on the same 0–100 scale.
function CPUCell({ container: c, trend, windowLabel }: CellProps) {
  return (
    <span className="cell-trend">
      {trend && (
        <Sparkline
          values={trend.cpuPercent}
          peaks={trend.cpuPercentMax}
          max={100}
          label={`${c.name} CPU, ${windowLabel}`}
          format={formatCPU}
        />
      )}
      <span>{formatCPU(c.cpuPercent)}</span>
    </span>
  )
}

// MemoryCell is the live memory use with its trend line, scaled to the
// container's limit (the host's memory if it has none), so a full-height line
// means it's at its limit. A stopped container has no limit in the live data;
// its old line is then scaled to its own highest point.
function MemoryCell({ container: c, trend, windowLabel }: CellProps) {
  return (
    <span className="cell-trend">
      {trend && (
        <Sparkline
          values={trend.memoryBytes}
          max={c.memoryLimitBytes ?? seriesMax(trend.memoryBytes)}
          label={`${c.name} memory, ${windowLabel}`}
          format={formatBytes}
        />
      )}
      <span>{formatBytes(c.memoryBytes)}</span>
    </span>
  )
}

// Pending is an action the platform accepted, with what the container
// looked like then: it's done once the polled container differs (stopped,
// running, or started again for a restart).
type Pending = { action: ContainerAction; state: string; startedAt: string | null; at: number }

// ContainerControls are Start, Stop and Restart for a container labelled
// ops.control (a game server). The platform does the action in the
// background; until a poll shows it done, the buttons say so instead.
// children (the Hide button) go at the end of the same row.
function ContainerControls({
  container: c,
  checkedAt,
  children,
}: {
  container: Container
  checkedAt: number
  children?: ReactNode
}) {
  const [action, run] = useAction()
  const [pending, setPending] = useState<Pending | null>(null)
  const waiting =
    pending !== null &&
    pending.state === c.state &&
    pending.startedAt === c.startedAt &&
    checkedAt - pending.at < PENDING_FOR_MS
  const running = c.state === 'running'

  const onAction = (a: ContainerAction) => {
    if (a !== 'start') {
      const question =
        `${a === 'stop' ? 'Stop' : 'Restart'} ${c.name}? Anyone using it is disconnected; ` +
        `it gets at least a minute to shut down cleanly first.`
      if (!window.confirm(question)) return
    }
    void run(async () => {
      await controlContainer(c.name, a)
      setPending({ action: a, state: c.state, startedAt: c.startedAt, at: Date.now() })
    })
  }

  if (waiting) {
    return (
      <div className="row-actions">
        <span className="muted" role="status">
          {PENDING_TEXT[pending.action]}
        </span>
        {children}
      </div>
    )
  }
  const busy = action.status === 'busy'
  return (
    <>
      <div className="row-actions">
        {running ? (
          <>
            <button
              type="button"
              className="small"
              onClick={() => onAction('restart')}
              disabled={busy}
              aria-label={`Restart ${c.name}`}
            >
              Restart
            </button>
            <button
              type="button"
              className="small"
              onClick={() => onAction('stop')}
              disabled={busy}
              aria-label={`Stop ${c.name}`}
            >
              Stop
            </button>
          </>
        ) : (
          <button
            type="button"
            className="small"
            onClick={() => onAction('start')}
            disabled={busy}
            aria-label={`Start ${c.name}`}
          >
            Start
          </button>
        )}
        {children}
      </div>
      <ActionError state={action} />
    </>
  )
}

// StaleBanner warns when the numbers may not reflect what's running now, and
// says which link in the chain is broken.
export function StaleBanner({ state }: { state: Extract<PollState<ContainersResponse>, { status: 'ok' }> }) {
  const { data, checkedAt, refreshError } = state
  const age = checkedAt - Date.parse(data.updatedAt)

  let reason: string | null = null
  if (refreshError !== null) reason = "Can't reach the dashboard server"
  else if (data.stale) reason = "The dashboard can't reach Docker"
  else if (age > STALE_AFTER_MS) reason = 'Updates from Docker have stopped'
  if (reason === null) return null

  return (
    <p role="status" className="banner">
      {reason}. Showing data from {formatDuration(age)} ago.
    </p>
  )
}
