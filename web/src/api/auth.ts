// API bearer token handling. The server writes the token to data/auth_token
// (or reads ATUM_AUTH_TOKEN / ATUM_AUTH_SECRET_FILE). Open the dashboard once
// with #token=<value> to store it in this browser; the fragment is never sent
// to the server and is removed from the address bar immediately.
const STORAGE_KEY = 'atum_token'

function captureTokenFromFragment() {
  const match = window.location.hash.match(/(?:^#|&)token=([^&]+)/)
  if (!match) return
  localStorage.setItem(STORAGE_KEY, decodeURIComponent(match[1]))
  history.replaceState(null, '', window.location.pathname + window.location.search)
}

captureTokenFromFragment()

export function getToken(): string {
  return localStorage.getItem(STORAGE_KEY) ?? ''
}

export function authHeaders(): Record<string, string> {
  const token = getToken()
  return token ? { Authorization: `Bearer ${token}` } : {}
}

// Browsers cannot set headers on WebSocket handshakes, so the token is passed
// as a query parameter; the server never logs query strings.
export function withWsToken(url: string): string {
  const token = getToken()
  return token ? `${url}?access_token=${encodeURIComponent(token)}` : url
}
