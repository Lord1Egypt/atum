// API bearer token handling. The server writes the token to data/auth_token
// (or reads ATUM_AUTH_TOKEN / ATUM_AUTH_SECRET_FILE). Open the dashboard once
// with #token=<value>; the fragment is never sent to the server and is
// removed from the address bar immediately. The token is kept in
// sessionStorage (cleared when the tab closes), never in localStorage, and
// is never placed in a URL: WebSockets use a single-use ticket instead.
const STORAGE_KEY = 'atum_token'

const DEV_BASE = window.location.port === '5173' ? 'http://127.0.0.1:9090' : ''

function captureTokenFromFragment() {
  // Tokens stored by earlier versions in persistent storage are removed.
  localStorage.removeItem(STORAGE_KEY)
  const match = window.location.hash.match(/(?:^#|&)token=([^&]+)/)
  if (!match) return
  sessionStorage.setItem(STORAGE_KEY, decodeURIComponent(match[1]))
  history.replaceState(null, '', window.location.pathname + window.location.search)
}

captureTokenFromFragment()

export function getToken(): string {
  return sessionStorage.getItem(STORAGE_KEY) ?? ''
}

// clearToken signs this tab out.
export function clearToken() {
  sessionStorage.removeItem(STORAGE_KEY)
}

export function authHeaders(): Record<string, string> {
  const token = getToken()
  return token ? { Authorization: `Bearer ${token}` } : {}
}

// Browsers cannot set headers on WebSocket handshakes. The page obtains a
// single-use ticket (valid for 30 s) with the bearer header and puts only
// that ticket in the WebSocket URL.
export async function wsUrlWithTicket(url: string): Promise<string> {
  const res = await fetch(`${DEV_BASE}/api/v1/auth/ws-ticket`, { method: 'POST', headers: authHeaders() })
  if (!res.ok) throw new Error(`ws ticket: HTTP ${res.status}`)
  const { ticket } = (await res.json()) as { ticket: string }
  return `${url}?ticket=${encodeURIComponent(ticket)}`
}
