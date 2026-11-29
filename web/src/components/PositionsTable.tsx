import { useState, useEffect } from 'react'
import { fetchPortfolio, type PositionData } from '../api/client'

interface Position {
  symbol: string
  exchange: string
  type: string
  side: string
  size: string
  entry: number
  mark: number
  pnl: number
  pnlPct: number
  lev: string
}


function apiToPosition(p: PositionData): Position {
  const pnlPct = p.entry_price > 0 ? ((p.current_price - p.entry_price) / p.entry_price * 100) : 0
  return {
    symbol: p.symbol,
    exchange: p.exchange,
    type: 'Crypto',
    // The server reports BUY/SELL (virtual venues hold longs only).
    side: ['buy', 'long'].includes(p.side.toLowerCase()) ? 'Long' : 'Short',
    size: `${p.size}`,
    entry: p.entry_price,
    mark: p.current_price,
    pnl: p.pnl,
    pnlPct: +pnlPct.toFixed(2),
    lev: '1x',
  }
}

export default function PositionsTable() {
  const [positions, setPositions] = useState<Position[]>([])

  useEffect(() => {
    let cancelled = false
    fetchPortfolio()
      .then(p => {
        if (cancelled) return
        setPositions(p.positions.map(apiToPosition))
      })
      .catch(() => { /* keep the empty state; no sample data */ })
    return () => { cancelled = true }
  }, [])

  const total = positions.reduce((s, p) => s + p.pnl, 0)

  return (
    <div className="card fade-in" style={{ animationDelay: '200ms', display: 'flex', flexDirection: 'column', height: '100%', minHeight: 0, overflow: 'hidden' }}>
      <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', padding: '12px 20px', borderBottom: '1px solid var(--border)' }}>
        <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
          <span style={{ fontSize: 12, fontWeight: 700, color: 'var(--text-1)' }}>Positions</span>
          <span style={{ fontSize: 10, fontWeight: 600, color: 'var(--text-3)', background: 'var(--bg-2)', padding: '1px 6px', borderRadius: 4 }}>{positions.length}</span>
        </div>
        <span className="mono" style={{ fontSize: 12, fontWeight: 700, color: total >= 0 ? '#10b981' : '#ef4444' }}>
          {total >= 0 ? '+' : '-'}${Math.abs(total).toFixed(2)}
        </span>
      </div>

      <div style={{ flex: 1, overflow: 'auto', minHeight: 0 }}>
      <table style={{ width: '100%', borderCollapse: 'collapse' }}>
        <thead>
          <tr style={{ fontSize: 10, color: 'var(--text-3)', fontWeight: 500, textTransform: 'uppercase', letterSpacing: '0.04em' }}>
            <th style={{ textAlign: 'left', padding: '8px 20px', fontWeight: 500 }}>Symbol</th>
            <th style={{ textAlign: 'left', padding: '8px 12px', fontWeight: 500 }}>Side</th>
            <th style={{ textAlign: 'right', padding: '8px 12px', fontWeight: 500 }}>Size</th>
            <th style={{ textAlign: 'center', padding: '8px 12px', fontWeight: 500 }}>Leverage</th>
            <th style={{ textAlign: 'right', padding: '8px 12px', fontWeight: 500 }}>Entry</th>
            <th style={{ textAlign: 'right', padding: '8px 12px', fontWeight: 500 }}>Mark</th>
            <th style={{ textAlign: 'right', padding: '8px 20px', fontWeight: 500 }}>PnL</th>
          </tr>
        </thead>
        <tbody>
          {positions.length === 0 && (
            <tr>
              <td colSpan={7} style={{ padding: '24px 20px', textAlign: 'center', fontSize: 11, color: 'var(--text-3)' }}>
                No open fictional positions.
              </td>
            </tr>
          )}
          {positions.map((p) => {
            const isUp = p.pnl >= 0
            return (
              <tr
                key={`${p.symbol}-${p.exchange}`}
                style={{ borderTop: '1px solid rgba(255,255,255,0.025)', cursor: 'pointer', transition: 'background 0.15s' }}
                onMouseEnter={(e) => e.currentTarget.style.background = 'rgba(255,255,255,0.015)'}
                onMouseLeave={(e) => e.currentTarget.style.background = 'transparent'}
              >
                <td style={{ padding: '10px 20px' }}>
                  <div style={{ display: 'flex', flexDirection: 'column', gap: 2 }}>
                    <span style={{ fontSize: 12, fontWeight: 600, color: 'var(--text-1)' }}>{p.symbol}</span>
                    <div style={{ display: 'flex', gap: 6, alignItems: 'center' }}>
                      <span style={{ fontSize: 9, color: 'var(--text-3)' }}>{p.exchange}</span>
                      <span style={{ fontSize: 8, fontWeight: 600, padding: '0 4px', borderRadius: 3, color: 'var(--text-3)', background: 'var(--bg-2)' }}>{p.type}</span>
                    </div>
                  </div>
                </td>
                <td style={{ padding: '10px 12px' }}>
                  <span style={{
                    fontSize: 10, fontWeight: 600, padding: '2px 6px', borderRadius: 4,
                    color: p.side === 'Long' ? '#10b981' : '#ef4444',
                    background: p.side === 'Long' ? 'rgba(16,185,129,0.08)' : 'rgba(239,68,68,0.08)',
                  }}>{p.side}</span>
                </td>
                <td className="mono" style={{ padding: '10px 12px', textAlign: 'right', fontSize: 11, color: 'var(--text-2)' }}>{p.size}</td>
                <td className="mono" style={{ padding: '10px 12px', textAlign: 'center', fontSize: 10, color: 'var(--text-3)' }}>{p.lev}</td>
                <td className="mono" style={{ padding: '10px 12px', textAlign: 'right', fontSize: 11, color: 'var(--text-3)' }}>
                  {p.entry >= 1000 ? `$${p.entry.toLocaleString(undefined, { maximumFractionDigits: 2 })}` : p.entry < 10 ? p.entry.toFixed(4) : `$${p.entry.toFixed(2)}`}
                </td>
                <td className="mono" style={{ padding: '10px 12px', textAlign: 'right', fontSize: 11, color: 'var(--text-1)', fontWeight: 500 }}>
                  {p.mark >= 1000 ? `$${p.mark.toLocaleString(undefined, { maximumFractionDigits: 2 })}` : p.mark < 10 ? p.mark.toFixed(4) : `$${p.mark.toFixed(2)}`}
                </td>
                <td style={{ padding: '10px 20px', textAlign: 'right' }}>
                  <div className="mono" style={{ fontSize: 12, fontWeight: 700, color: isUp ? '#10b981' : '#ef4444' }}>
                    {isUp ? '+' : '-'}${Math.abs(p.pnl).toFixed(2)}
                  </div>
                  <div className="mono" style={{ fontSize: 9, color: isUp ? 'rgba(16,185,129,0.6)' : 'rgba(239,68,68,0.6)' }}>
                    {isUp ? '+' : ''}{p.pnlPct}%
                  </div>
                </td>
              </tr>
            )
          })}
        </tbody>
      </table>
      </div>
    </div>
  )
}
