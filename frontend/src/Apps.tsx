import { useRef, useState, type FormEvent } from 'react'
import { createApp, fetchApps, fetchEvents, type AppKind, type NewApp } from './api'
import { AppCard, EventsList } from './appParts'
import { clearFlash, readFlash, type Flash } from './flash'
import { appHref } from './route'
import { ActionError, Card, Field, Loaded, PageHeader } from './ui'
import { useAction } from './useAction'
import { usePolling } from './usePolling'

const APPS_REFRESH_MS = 10_000

// AppsPage lists the platform's apps and registers new ones.
export function AppsPage() {
  const state = usePolling(fetchApps, APPS_REFRESH_MS)
  const events = usePolling(fetchEvents, APPS_REFRESH_MS)
  const form = useRef<HTMLDivElement>(null)
  const toForm = () => {
    form.current?.scrollIntoView({ behavior: 'smooth', block: 'start' })
    form.current?.querySelector('input')?.focus({ preventScroll: true })
  }

  return (
    <>
      <PageHeader
        title="Apps"
        subtitle="Deployed from GitHub, each at its own address."
        actions={
          <button type="button" className="primary" onClick={toForm}>
            New app
          </button>
        }
      />
      <div className="stack">
        <FlashNotice />
        <Loaded state={state} what="apps">
          {(apps) =>
            apps.length === 0 ? (
              <p className="muted">No apps yet.</p>
            ) : (
              <div className="card-grid">
                {apps.map((a) => (
                  <AppCard key={a.id} app={a} />
                ))}
              </div>
            )
          }
        </Loaded>
        <Card title="Recent events">
          <p className="muted card-intro">
            What the platform found wrong and put right: apps that stopped, containers that went missing, routes that
            changed.
          </p>
          <Loaded state={events} what="events">
            {(es, checkedAt) => <EventsList events={es} now={checkedAt} emptyText="Nothing has needed fixing." />}
          </Loaded>
        </Card>
        <div ref={form}>
          <Card title="Register an app">
            <NewAppForm />
          </Card>
        </div>
      </div>
    </>
  )
}

// FlashNotice shows what a deletion left behind, until it's dismissed.
function FlashNotice() {
  const [flash, setFlashState] = useState<Flash | null>(readFlash)
  if (flash === null) return null
  const dismiss = () => {
    clearFlash()
    setFlashState(null)
  }
  return (
    <div className="notice" role="status">
      <div className="notice-head">
        <strong>{flash.title}</strong>
        <button type="button" className="small" onClick={dismiss}>
          Dismiss
        </button>
      </div>
      {flash.lines.map((l) => (
        <p key={l}>{l}</p>
      ))}
      {flash.commands.length > 0 && <pre className="command">{flash.commands.join('\n')}</pre>}
    </div>
  )
}

// NewAppForm registers a website (a port and a health check) or a worker
// (no website; optionally a data folder kept across deploys). The kind can't
// be changed later.
function NewAppForm() {
  const [name, setName] = useState('')
  const [repoUrl, setRepoUrl] = useState('')
  const [sourceDir, setSourceDir] = useState('')
  const [kind, setKind] = useState<AppKind>('web')
  const [port, setPort] = useState('8080')
  const [healthCheckPath, setHealthCheckPath] = useState('/')
  const [dataPath, setDataPath] = useState('')
  const [action, run] = useAction()
  const worker = kind === 'worker'

  const onSubmit = (e: FormEvent) => {
    e.preventDefault()
    void run(async () => {
      const body: NewApp = worker
        ? { name, repoUrl, sourceDir, kind, ...(dataPath !== '' && { dataPath }) }
        : { name, repoUrl, sourceDir, kind, port: Number(port), healthCheckPath }
      const app = await createApp(body)
      window.location.hash = appHref(app.id)
    })
  }

  return (
    <form className="form" onSubmit={onSubmit}>
      <Field
        label="Name"
        hint={worker ? 'Lowercase letters, digits and hyphens.' : "Lowercase letters, digits and hyphens. Also the app's subdomain."}
      >
        <input value={name} onChange={(e) => setName(e.target.value)} required />
      </Field>
      <Field label="GitHub repository" hint="https://github.com/owner/repo">
        <input type="url" value={repoUrl} onChange={(e) => setRepoUrl(e.target.value)} required />
      </Field>
      <Field label="Source directory" hint="Folder with the Dockerfile; empty for the repo's root.">
        <input value={sourceDir} onChange={(e) => setSourceDir(e.target.value)} placeholder="e.g. examples/hello" />
      </Field>
      <Field
        label="Kind"
        hint={
          worker
            ? 'No website, e.g. a bot. One copy runs at a time: a deploy stops the old version, then starts the new one, which must keep running for 15 seconds.'
            : 'Served over HTTP, and checked before it goes live. Can’t be changed later.'
        }
      >
        <select value={kind} onChange={(e) => setKind(e.target.value as AppKind)}>
          <option value="web">Website</option>
          <option value="worker">Worker (no website)</option>
        </select>
      </Field>
      {worker ? (
        <Field
          label="Data folder"
          hint="Optional. A folder in the container kept across deploys (a Docker volume), e.g. /app/data. Can’t be changed later."
        >
          <input
            className="mono"
            value={dataPath}
            onChange={(e) => setDataPath(e.target.value.trim())}
            placeholder="e.g. /app/data"
            pattern="(/[A-Za-z0-9._\-]+)+"
            title="An absolute folder, e.g. /app/data, with no trailing slash"
            spellCheck={false}
          />
        </Field>
      ) : (
        <div className="form-row">
          <Field label="Port" hint="Inside its container.">
            <input type="number" min={1} max={65535} value={port} onChange={(e) => setPort(e.target.value)} required />
          </Field>
          <Field label="Health check path" hint="Must answer 2xx or 3xx to go live.">
            <input value={healthCheckPath} onChange={(e) => setHealthCheckPath(e.target.value)} required />
          </Field>
        </div>
      )}
      <p className="muted">Each app gets 256 MiB of memory and half a CPU core.</p>
      <div>
        <button type="submit" className="primary" disabled={action.status === 'busy'}>
          Register
        </button>
      </div>
      <ActionError state={action} />
    </form>
  )
}
