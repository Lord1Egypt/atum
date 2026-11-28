package api

import (
	"crypto/subtle"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5/middleware"
)

// publicPaths are reachable without a token: liveness and version only.
var publicPaths = map[string]bool{
	"/api/v1/system/health":  true,
	"/api/v1/system/version": true,
}

// requireToken enforces a bearer token on the routes it wraps (the API group
// and the WebSocket), except publicPaths and CORS preflights. It fails closed:
// an empty configured token rejects all protected requests. Browsers cannot
// set headers on WebSocket handshakes, so /ws also accepts a single-use
// ticket (see wsticket.go) in the query string; the long-lived token is never
// accepted in a URL.
func requireToken(token string, tickets *ticketStore) func(http.Handler) http.Handler {
	expected := []byte(token)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if publicPaths[r.URL.Path] || r.Method == http.MethodOptions {
				next.ServeHTTP(w, r)
				return
			}
			if len(expected) == 0 {
				writeAuthError(w, http.StatusServiceUnavailable, "authentication is not configured")
				return
			}
			got := ""
			if h := r.Header.Get("Authorization"); strings.HasPrefix(h, "Bearer ") {
				got = strings.TrimPrefix(h, "Bearer ")
			} else if r.URL.Path == "/ws" && tickets != nil && tickets.redeem(r.URL.Query().Get("ticket")) {
				next.ServeHTTP(w, r)
				return
			}
			if got == "" || subtle.ConstantTimeCompare([]byte(got), expected) != 1 {
				writeAuthError(w, http.StatusUnauthorized, "missing or invalid bearer token")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func writeAuthError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("WWW-Authenticate", `Bearer realm="atum"`)
	w.WriteHeader(status)
	w.Write([]byte(`{"error":"` + msg + `"}`))
}

// originAllowed reports whether a browser Origin header is on the allowlist.
// Requests without an Origin (non-browser clients) are allowed; they still
// need a valid token.
func originAllowed(origin string, allowed []string) bool {
	return originAllowedFor(origin, "", allowed)
}

// originAllowedFor also accepts a same-origin request: an Origin whose host
// equals the request's Host. A page on another site cannot send that Origin.
func originAllowedFor(origin, host string, allowed []string) bool {
	if origin == "" {
		return true
	}
	if host != "" && (strings.EqualFold(origin, "http://"+host) || strings.EqualFold(origin, "https://"+host)) {
		return true
	}
	for _, a := range allowed {
		if strings.EqualFold(origin, a) {
			return true
		}
	}
	return false
}

// rejectForeignOrigins blocks requests carrying an Origin that is not on the
// allowlist, so a page on another site cannot drive the API from the
// operator's browser even if it can guess the endpoints.
func rejectForeignOrigins(allowed []string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !originAllowedFor(r.Header.Get("Origin"), r.Host, allowed) {
				writeAuthError(w, http.StatusForbidden, "origin not allowed")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

const contentSecurityPolicy = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; " +
	"img-src 'self' data:; font-src 'self'; connect-src 'self'; object-src 'none'; base-uri 'none'; " +
	"form-action 'self'; frame-src 'none'; frame-ancestors 'none'; worker-src 'self'; manifest-src 'self'"

// securityHeaders forbids framing (clickjacking) and MIME sniffing on every
// response.
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Frame-Options", "DENY")
		// Same-origin only: no third-party scripts, styles, fonts or frames
		// can run next to the operator's credentials. Inline style
		// attributes are allowed (React style props); inline scripts are not.
		h.Set("Content-Security-Policy", contentSecurityPolicy)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}

// requestLogger logs method, path, status and duration. It omits the query
// string, which may carry an access token or provider parameters.
func requestLogger(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
		start := time.Now()
		next.ServeHTTP(ww, r)
		log.Printf("%s %s %d %s", r.Method, r.URL.Path, ww.Status(), time.Since(start).Round(time.Microsecond))
	})
}
