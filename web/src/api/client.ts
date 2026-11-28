import { authHeaders } from './auth'

const DEV_BASE = window.location.port === '5173' ? 'http://127.0.0.1:9090' : ''
const API_BASE = `${DEV_BASE}/api/v1`

async function get<T>(path: string): Promise<T> {
  const res = await fetch(`${API_BASE}${path}`, { headers: authHeaders() })
  if (!res.ok) {
    const body = await res.json().catch(() => ({}))
    throw new Error(body.error || `HTTP ${res.status}`)
  }
  return res.json()
}

// ─── System ────────────────────────────────────────────────────────

export async function fetchHealth() {
  return get<{ status: string; version: string }>('/system/health')
}

export async function fetchVersion() {
  return get<{ version: string }>('/system/version')
}

// ─── Market Data ───────────────────────────────────────────────────

export interface PriceData {
  symbol: string
  bid: number
  ask: number
  last: number
  volume_24h: number
  timestamp: string
  // OBSERVED (external venue API), SYNTHETIC, REPLAY or SIMULATED
  provenance?: string
  source?: string
}

export async function fetchPrice(symbol: string, exchange = 'binance') {
  return get<PriceData>(`/price?symbol=${encodeURIComponent(symbol)}&exchange=${exchange}`)
}

export interface CandleData {
  open: number
  high: number
  low: number
  close: number
  volume: number
  timestamp: string
}

export async function fetchCandles(symbol: string, timeframe = '1h', limit = 100, exchange = 'binance') {
  return get<CandleData[]>(`/candles?symbol=${encodeURIComponent(symbol)}&timeframe=${timeframe}&limit=${limit}&exchange=${exchange}`)
}

// Candles plus the server's provenance labels (X-Atum-Provenance/-Source).
export async function fetchCandlesLabeled(symbol: string, timeframe: string, limit: number, exchange = 'binance') {
  const res = await fetch(`${API_BASE}/candles?symbol=${encodeURIComponent(symbol)}&timeframe=${timeframe}&limit=${limit}&exchange=${encodeURIComponent(exchange)}`, { headers: authHeaders() })
  if (!res.ok) {
    const body = await res.json().catch(() => ({}))
    throw new Error(body.error || `HTTP ${res.status}`)
  }
  return {
    candles: (await res.json()) as CandleData[],
    provenance: res.headers.get('X-Atum-Provenance') ?? 'UNKNOWN',
    source: res.headers.get('X-Atum-Source') ?? exchange,
  }
}

// ─── Account ───────────────────────────────────────────────────────

export interface BalanceData {
  asset: string
  free: number
  locked: number
  total: number
}

export async function fetchBalances(exchange = 'binance') {
  return get<BalanceData[]>(`/balances?exchange=${exchange}`)
}

export interface PositionData {
  symbol: string
  side: string
  size: number
  entry_price: number
  current_price: number
  pnl: number
  exchange: string
  opened_at: string
}

export async function fetchPositions(exchange = 'binance') {
  return get<PositionData[]>(`/positions?exchange=${exchange}`)
}

export interface ExchangeInfo {
  name: string
  connected: boolean
  virtual: boolean
  caps: {
    name: string
    websocket: boolean
    margin: boolean
    futures: boolean
    order_types: string[]
  }
}

export async function fetchExchanges() {
  return get<ExchangeInfo[]>('/exchanges')
}

export interface PortfolioData {
  balances: BalanceData[]
  positions: PositionData[]
  total_pnl: number
  exchanges: Record<string, {
    total: number
    balances: BalanceData[]
    positions: PositionData[]
  }>
}

export async function fetchPortfolio() {
  return get<PortfolioData>('/portfolio')
}

// ─── Experiments ───────────────────────────────────────────────────

async function post<T>(path: string, body?: unknown): Promise<T> {
  const res = await fetch(`${API_BASE}${path}`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', ...authHeaders() },
    body: body === undefined ? undefined : JSON.stringify(body),
  })
  const data = await res.json().catch(() => ({}))
  if (!res.ok) throw new Error((data as { error?: string }).error || `HTTP ${res.status}`)
  return data as T
}

export interface ExperimentSpec {
  name: string
  objective: string
  venue: string
  symbols: string[]
  interval_seconds?: number
  max_cycles?: number
  max_minutes?: number
  max_tokens?: number
  trigger_move_pct?: number
  persona?: string
  persona_version?: string
  max_cost_usd?: number
}

export interface Persona {
  name: string
  version: string
  text: string
}

export async function fetchPersonas() {
  return get<Persona[]>('/personas')
}

export interface Experiment {
  id: string
  spec: ExperimentSpec
  status: 'created' | 'running' | 'paused' | 'stopped' | 'completed' | 'failed'
  reason?: string
  cycles: number
  consecutive_failures: number
  tokens_used: number
  cost_usd: number
  created_at: string
  started_at?: string
  ended_at?: string
}

export interface ExperimentEvent {
  seq: number
  kind: 'lifecycle' | 'cycle' | 'cycle_error'
  cycle?: number
  trigger?: string
  tools?: string[]
  text?: string
  model?: string
  duration_ms?: number
  tokens?: number
  created_at: string
}

export async function fetchExperiments() {
  return get<Experiment[]>('/experiments')
}

export async function createExperiment(spec: ExperimentSpec) {
  return post<Experiment>('/experiments', spec)
}

export async function experimentAction(id: string, action: 'start' | 'pause' | 'resume' | 'stop') {
  return post<Experiment>(`/experiments/${encodeURIComponent(id)}/${action}`)
}

export async function fetchExperimentEvents(id: string, after = 0) {
  return get<ExperimentEvent[]>(`/experiments/${encodeURIComponent(id)}/events?after=${after}&limit=200`)
}
