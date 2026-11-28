import { useCallback, useEffect, useState } from 'react'
import {
  createExperiment, experimentAction, fetchExchanges, fetchExperimentEvents, fetchExperiments, fetchPersonas,
  type Experiment, type ExperimentEvent, type Persona,
} from '../api/client'

const statusColor: Record<Experiment['status'], string> = {
  created: '#94a3b8', running: '#10b981', paused: '#f59e0b', stopped: '#64748b', completed: '#6366f1', failed: '#ef4444',
}

function fmtTime(s?: string) {
  return s ? new Date(s).toLocaleString() : '—'
}

export default function ExperimentsPanel() {
  const [list, setList] = useState<Experiment[]>([])
  const [venues, setVenues] = useState<string[]>([])
  const [selected, setSelected] = useState<string | null>(null)
  const [events, setEvents] = useState<ExperimentEvent[]>([])
  const [error, setError] = useState('')
  const [personas, setPersonas] = useState<Persona[]>([])
  const [form, setForm] = useState({ name: '', objective: '', venue: '', symbols: 'BTC/USDT', interval: 60, cycles: 60, minutes: 60, tokens: 200000, movePct: 0, persona: 'standard', maxCost: 0 })

  const refresh = useCallback(() => {
    fetchExperiments().then(setList).catch(e => setError(String(e.message || e)))
  }, [])

  useEffect(() => {
    refresh()
    fetchExchanges()
      .then(ex => {
        const v = ex.filter(e => e.virtual).map(e => e.name)
        setVenues(v)
        setForm(f => ({ ...f, venue: f.venue || v[0] || '' }))
      })
      .catch(() => {})
    fetchPersonas().then(setPersonas).catch(() => {})
    const t = setInterval(refresh, 5000)
    return () => clearInterval(t)
  }, [refresh])

  useEffect(() => {
    if (!selected) return
    let cancelled = false
    const load = () => fetchExperimentEvents(selected).then(ev => { if (!cancelled) setEvents(ev) }).catch(() => {})
    load()
    const t = setInterval(load, 5000)
    return () => { cancelled = true; clearInterval(t) }
  }, [selected])

  const act = (id: string, action: 'start' | 'pause' | 'resume' | 'stop') => {
    setError('')
    experimentAction(id, action).then(refresh).catch(e => setError(String(e.message || e)))
  }

  const submit = (e: React.FormEvent) => {
    e.preventDefault()
    setError('')
    createExperiment({
      name: form.name, objective: form.objective, venue: form.venue,
      symbols: form.symbols.split(',').map(s => s.trim()).filter(Boolean),
      interval_seconds: form.interval, max_cycles: form.cycles, max_minutes: form.minutes, max_tokens: form.tokens,
      trigger_move_pct: form.movePct > 0 ? form.movePct : undefined,
      persona: form.persona,
      max_cost_usd: form.maxCost > 0 ? form.maxCost : undefined,
    })
      .then(x => { setSelected(x.id); refresh() })
      .catch(err => setError(String(err.message || err)))
  }

  const input = 'w-full bg-[var(--bg-2)] border border-white/[0.06] rounded px-2 py-1.5 text-[12px] text-[var(--text-1)]'
  const current = list.find(x => x.id === selected)

  return (
    <div className="grid gap-3" style={{ gridTemplateColumns: '360px 1fr', height: 'calc(100vh - 100px)' }}>
      <div className="flex flex-col gap-3 min-h-0">
        <form onSubmit={submit} className="card p-4 flex flex-col gap-2">
          <div className="text-xs font-bold text-[var(--text-1)]">New autonomous experiment</div>
          <p className="text-[10px] text-[var(--text-3)]">Fictional account only. Orders pass the execution gateway and its risk limits.</p>
          <input className={input} placeholder="Name" value={form.name} onChange={e => setForm({ ...form, name: e.target.value })} required />
          <textarea className={input} placeholder="Objective" rows={3} maxLength={2000} value={form.objective} onChange={e => setForm({ ...form, objective: e.target.value })} required />
          <select className={input} value={form.venue} onChange={e => setForm({ ...form, venue: e.target.value })}>
            {venues.length === 0 && <option value="">No virtual venue configured</option>}
            {venues.map(v => <option key={v} value={v}>{v}</option>)}
          </select>
          <input className={input} placeholder="Symbols (comma-separated)" value={form.symbols} onChange={e => setForm({ ...form, symbols: e.target.value })} />
          <select className={input} value={form.persona} onChange={e => setForm({ ...form, persona: e.target.value })} title="Research persona (reviewed prompt)">
            {personas.length === 0 && <option value="standard">standard</option>}
            {personas.map(p => <option key={p.name} value={p.name}>{p.name} · v{p.version}</option>)}
          </select>
          <div className="grid grid-cols-2 gap-2 text-[10px] text-[var(--text-3)]">
            <label>Interval (s)<input className={input} type="number" min={5} value={form.interval} onChange={e => setForm({ ...form, interval: +e.target.value })} /></label>
            <label>Max cycles<input className={input} type="number" min={1} value={form.cycles} onChange={e => setForm({ ...form, cycles: +e.target.value })} /></label>
            <label>Max minutes<input className={input} type="number" min={1} value={form.minutes} onChange={e => setForm({ ...form, minutes: +e.target.value })} /></label>
            <label>Max tokens<input className={input} type="number" min={1} value={form.tokens} onChange={e => setForm({ ...form, tokens: +e.target.value })} /></label>
            <label className="col-span-2">Max cost USD (0 = token cap only; needs configured model prices)<input className={input} type="number" min={0} step={0.01} value={form.maxCost} onChange={e => setForm({ ...form, maxCost: +e.target.value })} /></label>
            <label className="col-span-2">Wake early on price move % (0 = schedule only)<input className={input} type="number" min={0} max={50} step={0.05} value={form.movePct} onChange={e => setForm({ ...form, movePct: +e.target.value })} /></label>
          </div>
          <button type="submit" className="mt-1 rounded bg-[rgba(99,102,241,0.15)] text-[#a5b4fc] text-[12px] font-semibold py-1.5 border-none cursor-pointer">Create</button>
          {error && <div className="text-[11px] text-[#ef4444]">{error}</div>}
        </form>

        <div className="card flex-1 min-h-0 overflow-auto">
          {list.length === 0 && <div className="p-4 text-[11px] text-[var(--text-3)]">No experiments yet.</div>}
          {list.map(x => (
            <div key={x.id} onClick={() => setSelected(x.id)}
              className={`px-4 py-2.5 border-b border-white/[0.04] cursor-pointer ${selected === x.id ? 'bg-white/[0.03]' : ''}`}>
              <div className="flex items-center justify-between">
                <span className="text-[12px] font-semibold text-[var(--text-1)]">{x.spec.name}</span>
                <span className="text-[10px] font-bold uppercase" style={{ color: statusColor[x.status] }}>{x.status}</span>
              </div>
              <div className="text-[10px] text-[var(--text-3)] mono">
                {x.cycles}/{x.spec.max_cycles} cycles · {x.tokens_used.toLocaleString()}/{x.spec.max_tokens?.toLocaleString()} tokens · ${(x.cost_usd ?? 0).toFixed(4)}{x.spec.max_cost_usd ? ` of $${x.spec.max_cost_usd}` : ''} · {x.spec.venue} · {x.spec.persona || 'standard'}
              </div>
            </div>
          ))}
        </div>
      </div>

      <div className="card flex flex-col min-h-0 overflow-hidden">
        {!current && <div className="p-6 text-[12px] text-[var(--text-3)]">Select an experiment to see its activity.</div>}
        {current && (
          <>
            <div className="px-5 py-3 border-b border-white/[0.06] flex items-center justify-between gap-3">
              <div className="min-w-0">
                <div className="text-[13px] font-bold text-[var(--text-1)]">{current.spec.name}</div>
                <div className="text-[10px] text-[var(--text-3)] truncate">{current.spec.objective}</div>
                <div className="text-[10px] text-[var(--text-3)]">
                  started {fmtTime(current.started_at)} · {current.reason || 'no status reason'}
                </div>
              </div>
              <div className="flex gap-1.5 shrink-0">
                {(current.status === 'created') && <button onClick={() => act(current.id, 'start')} className="btn-sm">Start</button>}
                {(current.status === 'paused') && <button onClick={() => act(current.id, 'resume')} className="btn-sm">Resume</button>}
                {(current.status === 'running') && <button onClick={() => act(current.id, 'pause')} className="btn-sm">Pause</button>}
                {['created', 'running', 'paused'].includes(current.status) && <button onClick={() => act(current.id, 'stop')} className="btn-sm">Stop</button>}
              </div>
            </div>
            <div className="flex-1 overflow-auto">
              {events.length === 0 && <div className="p-5 text-[11px] text-[var(--text-3)]">No events yet.</div>}
              {[...events].reverse().map(ev => (
                <div key={ev.seq} className="px-5 py-2.5 border-b border-white/[0.03]">
                  <div className="flex items-center gap-2 text-[10px] text-[var(--text-3)] mono">
                    <span>{fmtTime(ev.created_at)}</span>
                    <span className={ev.kind === 'cycle_error' ? 'text-[#ef4444]' : ev.kind === 'cycle' ? 'text-[#10b981]' : ''}>{ev.kind}</span>
                    {ev.cycle ? <span>#{ev.cycle}</span> : null}
                    {ev.trigger && <span>{ev.trigger}</span>}
                    {ev.model && <span>{ev.model}</span>}
                    {ev.tokens ? <span>{ev.tokens} tok</span> : null}
                    {ev.duration_ms ? <span>{ev.duration_ms} ms</span> : null}
                  </div>
                  {ev.tools && ev.tools.length > 0 && <div className="text-[10px] text-[#818cf8] mono">tools: {ev.tools.join(', ')}</div>}
                  {ev.text && <pre className="text-[11px] text-[var(--text-2)] whitespace-pre-wrap mt-1 font-sans">{ev.text}</pre>}
                </div>
              ))}
            </div>
          </>
        )}
      </div>
    </div>
  )
}
