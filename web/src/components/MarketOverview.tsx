import { useState, useEffect } from 'react'
import { useWS } from '../hooks/WebSocketProvider'
import { fetchPrice, type PriceData } from '../api/client'

type AC = 'all' | 'crypto' | 'forex' | 'stocks' | 'index'

interface MarketItem {
  sym: string
  price: number
  change: number
  exchange: string
  class: AC
  live: boolean
  provenance: string
}

// Rows are per venue and symbol: the same symbol on two venues never merges.
const rowKey = (m: { exchange: string; sym: string }) => `${m.exchange}|${m.sym}`

const SYMBOLS: { sym: string; exchange: string; class: AC }[] = [
  { sym: 'BTC/USDT', exchange: 'Binance', class: 'crypto' },
  { sym: 'ETH/USDT', exchange: 'Binance', class: 'crypto' },
  { sym: 'SOL/USDT', exchange: 'Binance', class: 'crypto' },
  { sym: 'BNB/USDT', exchange: 'Binance', class: 'crypto' },
  { sym: 'EUR/USD', exchange: 'MT5', class: 'forex' },
  { sym: 'GBP/JPY', exchange: 'MT5', class: 'forex' },
  { sym: 'XAU/USD', exchange: 'MT5', class: 'forex' },
  { sym: 'AAPL', exchange: 'IBKR', class: 'stocks' },
  { sym: 'NVDA', exchange: 'IBKR', class: 'stocks' },
  { sym: 'TSLA', exchange: 'IBKR', class: 'stocks' },
  { sym: 'NQ100', exchange: 'CME', class: 'index' },
  { sym: 'SPX', exchange: 'CME', class: 'index' },
  { sym: 'VIX', exchange: 'CME', class: 'index' },
]


const tabs: { id: AC; label: string }[] = [
  { id: 'all', label: 'All' },
  { id: 'crypto', label: 'Crypto' },
  { id: 'forex', label: 'Forex' },
  { id: 'stocks', label: 'Stocks' },
  { id: 'index', label: 'Index' },
]

function fmt(p: number, s: string) {
  if (p >= 10000) return `$${(p / 1000).toFixed(1)}k`
  if (p >= 100) return `$${p.toLocaleString()}`
  if (s.includes('/') && p < 10) return p.toFixed(4)
  return `$${p.toFixed(1)}`
}

export default function MarketOverview() {
  const { subscribe } = useWS()
  const [tab, setTab] = useState<AC>('all')
  // Only quotes actually received are listed; nothing is pre-filled.
  const [markets, setMarkets] = useState<MarketItem[]>([])
  const [hasLive, setHasLive] = useState(false)

  // Initial fetch for crypto prices
  useEffect(() => {
    let cancelled = false
    const cryptoSymbols = SYMBOLS.filter(s => s.class === 'crypto')
    Promise.allSettled(
      cryptoSymbols.map(s => fetchPrice(s.sym, 'binance'))
    ).then(results => {
      if (cancelled) return
      const updated: MarketItem[] = []
      results.forEach((r, i) => {
        if (r.status === 'fulfilled') {
          const p = r.value as PriceData
          const s = cryptoSymbols[i]
          updated.push({ sym: s.sym, exchange: p.source || 'binance', class: s.class, price: p.last, change: NaN, live: true, provenance: p.provenance || 'UNKNOWN' })
          setHasLive(true)
        }
      })
      setMarkets(updated)
    })
    return () => { cancelled = true }
  }, [])

  // Subscribe to real-time price updates
  useEffect(() => {
    return subscribe('price.update', (data) => {
      const symbol = data.symbol as string
      const last = data.last as number
      const changePct = data.change_pct as number
      if (!symbol || !last) return

      const change = typeof changePct === 'number' ? +changePct.toFixed(2) : NaN
      const exchange = (data.exchange as string) || ''
      const provenance = (data.provenance as string) || 'UNKNOWN'
      const key = rowKey({ exchange, sym: symbol })
      setMarkets(prev => {
        if (prev.some(m => rowKey(m) === key)) {
          return prev.map(m => rowKey(m) === key ? { ...m, price: last, change, live: true, provenance } : m)
        }
        const meta = SYMBOLS.find(s => s.sym === symbol)
        return [...prev, { sym: symbol, exchange, class: meta?.class || 'crypto', price: last, change, live: true, provenance }]
      })
      setHasLive(true)
    })
  }, [subscribe])

  const filtered = tab === 'all' ? markets : markets.filter(m => m.class === tab)

  return (
    <div className="card fade-in flex flex-col h-full min-h-0" style={{ animationDelay: '200ms' }}>
      <div className="flex items-center justify-between px-5 py-2.5 border-b border-white/[0.06]">
        <div className="flex items-center gap-2">
          <span className="text-xs font-bold text-[var(--text-1)]">Markets</span>
          {hasLive && (
            <span title="Quotes are streaming; each row shows where its price came from" className="text-[8px] font-bold px-1.5 py-0.5 rounded text-[var(--text-3)] bg-white/[0.04]">
              STREAMING
            </span>
          )}
        </div>
        <div className="flex gap-0.5">
          {tabs.map(t => (
            <button
              key={t.id}
              onClick={() => setTab(t.id)}
              className={`px-2 py-1 rounded text-[10px] font-semibold border-none cursor-pointer transition-all ${
                tab === t.id
                  ? 'bg-[rgba(99,102,241,0.1)] text-[#818cf8]'
                  : 'bg-transparent text-[var(--text-3)]'
              }`}
            >
              {t.label}
            </button>
          ))}
        </div>
      </div>

      <div className="flex-1 overflow-auto">
        {filtered.length === 0 && (
          <div className="px-5 py-6 text-center text-[11px] text-[var(--text-3)]">
            No quotes received.
          </div>
        )}
        {filtered.map(m => {
          const up = m.change >= 0
          return (
            <div
              key={rowKey(m)}
              className="flex items-center justify-between px-5 py-2.5 border-b border-white/[0.025] cursor-pointer hover:bg-white/[0.02] transition-colors"
            >
              <div className="flex items-center gap-2">
                <span className="text-xs font-semibold text-[var(--text-1)]">{m.sym}</span>
                <span className="text-[9px] text-[var(--text-3)]">{m.exchange}</span>
                <span title="Data provenance" className={`text-[8px] font-bold px-1 rounded ${m.provenance === 'OBSERVED' ? 'text-[#10b981] bg-[rgba(16,185,129,0.1)]' : 'text-[#f59e0b] bg-[rgba(245,158,11,0.1)]'}`}>{m.provenance}</span>
              </div>
              <div className="flex items-center gap-4">
                <span className="mono text-xs text-[var(--text-1)] font-medium">{fmt(m.price, m.sym)}</span>
                <span className={`mono text-[11px] font-semibold min-w-[52px] text-right ${Number.isNaN(m.change) ? 'text-[var(--text-3)]' : up ? 'text-[#10b981]' : 'text-[#ef4444]'}`}>
                  {Number.isNaN(m.change) ? '—' : `${up ? '+' : ''}${m.change}%`}
                </span>
              </div>
            </div>
          )
        })}
      </div>
    </div>
  )
}
