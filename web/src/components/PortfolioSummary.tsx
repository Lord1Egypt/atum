import { useState, useEffect } from 'react'
import { useWS } from '../hooks/WebSocketProvider'
import { fetchPortfolio, type BalanceData, type PositionData } from '../api/client'

interface StatItem {
  label: string
  value: string
  change: string
  pct: string
  up: boolean
}

// Shown until real account data arrives, and for metrics the server does not
// compute yet. Never replace these with sample figures.
const NOT_COMPUTED: StatItem[] = [
  { label: "Today's P&L", value: '—', change: 'not computed yet', pct: '—', up: true },
  { label: 'Win Rate', value: '—', change: 'not computed yet', pct: '—', up: true },
]

const EMPTY: StatItem[] = [
  { label: 'Portfolio Value', value: '—', change: 'no account data', pct: '—', up: true },
  { label: 'Unrealized P&L', value: '—', change: 'no account data', pct: '—', up: true },
  ...NOT_COMPUTED,
]

function fmtUsd(n: number): string {
  const abs = Math.abs(n)
  if (abs >= 1000000) return `${n >= 0 ? '' : '-'}$${(abs / 1000000).toFixed(2)}M`
  if (abs >= 1000) return `${n >= 0 ? '' : '-'}$${abs.toLocaleString(undefined, { maximumFractionDigits: 2 })}`
  return `${n >= 0 ? '' : '-'}$${abs.toFixed(2)}`
}

// Fictional account value: cash plus positions marked at their current price.
function buildStats(balances: BalanceData[], positions: PositionData[], totalPnl?: number): StatItem[] {
  const cash = balances.reduce((s, b) => s + b.total, 0)
  const totalValue = cash + positions.reduce((s, p) => s + p.size * p.current_price, 0)
  const pnl = totalPnl ?? positions.reduce((s, p) => s + p.pnl, 0)
  const pnlPct = totalValue > 0 ? (pnl / totalValue * 100) : 0

  return [
    {
      label: 'Portfolio Value',
      value: fmtUsd(totalValue),
      change: `fictional · cash ${fmtUsd(cash)}`,
      pct: '—',
      up: true,
    },
    {
      label: 'Unrealized P&L',
      value: `${pnl >= 0 ? '+' : ''}${fmtUsd(pnl)}`,
      change: `${positions.length} positions`,
      pct: `${pnlPct >= 0 ? '+' : ''}${pnlPct.toFixed(2)}%`,
      up: pnl >= 0,
    },
    ...NOT_COMPUTED,
  ]
}

export default function PortfolioSummary() {
  const { subscribe } = useWS()
  const [stats, setStats] = useState<StatItem[]>(EMPTY)
  const [exchanges, setExchanges] = useState<Record<string, { total: number }>>({})

  useEffect(() => {
    let cancelled = false
    fetchPortfolio()
      .then((p) => {
        if (cancelled || (!p.balances.length && !p.positions.length)) return
        setStats(buildStats(p.balances, p.positions, p.total_pnl))
      })
      .catch(() => { /* keep the empty state; no sample data */ })
    return () => { cancelled = true }
  }, [])

  useEffect(() => {
    return subscribe('portfolio.update', (data) => {
      const balances = (data.balances as BalanceData[]) || []
      const positions = (data.positions as PositionData[]) || []
      const totalPnl = data.total_pnl as number | undefined
      if (balances.length || positions.length) {
        setStats(buildStats(balances, positions, totalPnl))
      }
      if (data.exchanges) {
        setExchanges(data.exchanges as Record<string, { total: number }>)
      }
    })
  }, [subscribe])

  const exchangeNames = Object.keys(exchanges)

  return (
    <div className="card fade-in">
      <div className="grid grid-cols-4">
        {stats.map((s, i) => (
          <div
            key={s.label}
            className={`px-6 py-4 ${i < stats.length - 1 ? 'border-r border-white/[0.06]' : ''}`}
          >
            <div className="flex items-center justify-between mb-2.5">
              <span className="text-[11px] text-[var(--text-3)] font-medium">{s.label}</span>
              <span className={`mono text-[10px] font-semibold px-1.5 py-0.5 rounded ${
                s.up ? 'text-[#10b981] bg-[rgba(16,185,129,0.08)]' : 'text-[#ef4444] bg-[rgba(239,68,68,0.08)]'
              }`}>
                {s.pct}
              </span>
            </div>
            <div className={`mono text-[22px] font-extrabold tracking-tight leading-none ${
              s.label.includes('P&L') ? (s.up ? 'text-[#10b981]' : 'text-[#ef4444]') : 'text-[var(--text-1)]'
            }`}>
              {s.value}
            </div>
            <div className="text-[10px] text-[var(--text-3)] mt-1.5">{s.change}</div>
          </div>
        ))}
      </div>
      {exchangeNames.length >= 2 && (
        <div className="px-6 py-3 border-t border-white/[0.06] flex items-center gap-2 flex-wrap">
          {exchangeNames.map((name) => (
            <span
              key={name}
              className="text-[10px] font-medium px-2 py-0.5 rounded bg-white/[0.04] text-[var(--text-2)]"
            >
              {name.charAt(0).toUpperCase() + name.slice(1)} · {fmtUsd(exchanges[name].total)}
            </span>
          ))}
        </div>
      )}
    </div>
  )
}
