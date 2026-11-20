package main

import (
	"log"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// controllerAddr is the Controller's listen address. It must remain a
// loopback address: the request checks below are not authentication.
const controllerAddr = "127.0.0.1:9000"

// newServer builds the Controller's HTTP server. main uses it, so tests
// can prove the served handler is the hardened one and the bind address
// stays on loopback.
func newServer(manager AppManager) *http.Server {
	return &http.Server{
		Addr:              controllerAddr,
		Handler:           newHandler(manager),
		ReadHeaderTimeout: 5 * time.Second,
	}
}

// newHandler is the single constructor for the Controller's HTTP handler.
// It wraps the router with request hardening so that every route, including
// unknown paths, is checked before routing and before any body is read.
// main must serve newHandler, never newRouter directly.
func newHandler(manager AppManager) http.Handler {
	return requireLocalRequest(newRouter(manager))
}

// requireLocalRequest rejects requests that did not come from a local,
// non-browser client. It defends against DNS rebinding (Host check) and
// cross-site browser requests (Origin, Sec-Fetch-Site and Content-Type
// checks). It is not authentication: any local process can still call the
// Controller. See docs/security.md.
func requireLocalRequest(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isLocalHost(r.Host) {
			rejectRequest(w, r, "host", http.StatusForbidden, "forbidden")
			return
		}

		if !isNonBrowserRequest(r.Header) {
			rejectRequest(w, r, "browser-origin", http.StatusForbidden, "forbidden")
			return
		}

		if requiresJSONContentType(r) && !isJSONContentType(r.Header) {
			rejectRequest(w, r, "content-type", http.StatusUnsupportedMediaType,
				"content type must be application/json")
			return
		}

		next.ServeHTTP(w, r)
	})
}

// isLocalHost reports whether a Host header names the loopback interface.
// Only the exact names localhost, 127.0.0.1 and [::1] are accepted
// (case-insensitive), with an optional decimal port 1-65535. IP parsing is
// deliberately avoided so that alternate spellings (127.1, 2130706433,
// [0:0:0:0:0:0:0:1], zone identifiers) are rejected.
func isLocalHost(host string) bool {
	name, port, hasPort := host, "", false

	if strings.HasPrefix(host, "[") {
		end := strings.IndexByte(host, ']')
		if end < 0 {
			return false
		}

		name = host[:end+1]
		if rest := host[end+1:]; rest != "" {
			if rest[0] != ':' {
				return false
			}
			port, hasPort = rest[1:], true
		}
	} else if i := strings.IndexByte(host, ':'); i >= 0 {
		name, port, hasPort = host[:i], host[i+1:], true
	}

	if hasPort && !isValidPort(port) {
		return false
	}

	switch strings.ToLower(name) {
	case "localhost", "127.0.0.1", "[::1]":
		return true
	default:
		return false
	}
}

// isValidPort accepts canonical decimal ports 1-65535: ASCII digits only,
// no sign and no leading zero.
func isValidPort(port string) bool {
	if port == "" || len(port) > 5 || port[0] == '0' {
		return false
	}

	for i := 0; i < len(port); i++ {
		if port[i] < '0' || port[i] > '9' {
			return false
		}
	}

	n, err := strconv.Atoi(port)
	return err == nil && n >= 1 && n <= 65535
}

// isNonBrowserRequest rejects anything a browser marks as page-initiated.
// Any Origin header (even empty or "null") is refused; Sec-Fetch-Site is
// only allowed as a single "none" value (user-initiated navigation).
func isNonBrowserRequest(h http.Header) bool {
	if _, ok := h["Origin"]; ok {
		return false
	}

	if site, ok := h["Sec-Fetch-Site"]; ok {
		if len(site) != 1 || !strings.EqualFold(site[0], "none") {
			return false
		}
	}

	return true
}

// requiresJSONContentType reports whether the request's Content-Type must
// be application/json. GET and HEAD are exempt. Other methods are checked
// whenever a Content-Type is sent or a body may be present; the deploy
// endpoints always require it.
func requiresJSONContentType(r *http.Request) bool {
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		return false
	}

	if r.Method == http.MethodPost &&
		(r.URL.Path == "/deploy" || r.URL.Path == "/deploy/stream") {
		return true
	}

	_, hasContentType := r.Header["Content-Type"]

	return hasContentType || r.ContentLength != 0 || len(r.TransferEncoding) > 0
}

// isJSONContentType reports whether exactly one Content-Type header is
// present and its media type is application/json (parameters allowed).
func isJSONContentType(h http.Header) bool {
	values := h["Content-Type"]
	if len(values) != 1 {
		return false
	}

	mediaType, _, err := mime.ParseMediaType(values[0])

	return err == nil && mediaType == "application/json"
}

// rejectRequest logs the rejection once and writes a fixed JSON error. It
// never echoes request values in the response.
func rejectRequest(w http.ResponseWriter, r *http.Request, reason string, status int, message string) {
	log.Printf(
		"rejected request: reason=%s method=%q path=%q host=%q",
		reason,
		truncateForLog(r.Method),
		truncateForLog(r.URL.Path),
		truncateForLog(r.Host),
	)

	writeJSON(w, status, map[string]string{"error": message})
}

// truncateForLog bounds attacker-controlled values before they are logged.
func truncateForLog(s string) string {
	const maxLen = 128
	if len(s) > maxLen {
		return s[:maxLen]
	}
	return s
}
