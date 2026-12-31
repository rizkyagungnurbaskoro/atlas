package main

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"log"
	"mime"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/rizkyagungnurbaskoro/atlas/internal/apiauth"
	"github.com/rizkyagungnurbaskoro/atlas/internal/appaddr"
	"github.com/rizkyagungnurbaskoro/atlas/internal/controladdr"
	atlasdocker "github.com/rizkyagungnurbaskoro/atlas/internal/docker"
)

// listenAddr is the Controller's validated listen address. It is always a
// loopback address (127.0.0.1 or [::1]): the request checks below are a
// browser defence, and the API token is a single shared secret, not a
// substitute for network isolation.
//
// Build it only with loadListenAddr or defaultListenAddr: the zero value
// makes newServer panic, so a forgotten configuration cannot silently
// bind an unchecked address.
type listenAddr struct {
	addr string
}

// defaultListenAddr is the address used when ATLAS_CONTROLLER_ADDR is
// unset.
func defaultListenAddr() listenAddr {
	return listenAddr{addr: controladdr.DefaultAddr}
}

// loadListenAddr reads ATLAS_CONTROLLER_ADDR through lookup (normally
// os.LookupEnv). fromEnv reports whether the variable was set. Its error
// never contains the configured value.
func loadListenAddr(lookup func(string) (string, bool)) (addr listenAddr, fromEnv bool, err error) {
	value, fromEnv, err := controladdr.LoadListenAddr(lookup)
	if err != nil {
		return listenAddr{}, false, err
	}

	return listenAddr{addr: value}, fromEnv, nil
}

// String returns the address in host:port form.
func (a listenAddr) String() string {
	return a.addr
}

// port returns the listen port, or 0 if the address cannot be parsed
// (never the case for a listenAddr built by loadListenAddr or
// defaultListenAddr).
func (a listenAddr) port() uint16 {
	return addrPort(a.addr)
}

// addrPort returns the port of a host:port address, or 0.
func addrPort(addr string) uint16 {
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return 0
	}
	n, err := strconv.ParseUint(port, 10, 16)
	if err != nil {
		return 0
	}
	return uint16(n)
}

// reservedHostPorts are the host ports a deployed application may not
// publish: the Controller's listen port and the port atlas-proxy
// publishes (ATLAS_PROXY_ADDR when set, otherwise 8080). A custom proxy
// port frees the default 8080, which is no longer used by the proxy.
type reservedHostPorts struct {
	controller uint16
	proxy      uint16
}

// reservedHostPortsFor returns the reserved ports for a Controller
// listening on addr whose proxy publishes proxyPort. A zero proxyPort
// selects the default proxy port (8080, from appaddr.DefaultProxyAddr).
func reservedHostPortsFor(addr listenAddr, proxyPort uint16) reservedHostPorts {
	if proxyPort == 0 {
		proxyPort = addrPort(appaddr.DefaultProxyAddr)
	}
	return reservedHostPorts{
		controller: addr.port(),
		proxy:      proxyPort,
	}
}

// msgReservedHostPort is the fixed client message for a spec that would
// publish a reserved port.
const msgReservedHostPort = "host_port is reserved by Atlas: it is the controller's or the proxy's port; choose another host port"

// allow answers 400 and returns false when spec publishes a reserved
// port. spec must already be valid.
func (p reservedHostPorts) allow(w http.ResponseWriter, spec atlasdocker.DeploySpec) bool {
	if spec.HostPort != 0 && (spec.HostPort == p.controller || spec.HostPort == p.proxy) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": msgReservedHostPort})
		return false
	}
	return true
}

// authConfig is the Controller's API token configuration. Build it only
// with newAuthConfig, loadAuthConfig or authDisabled: the zero value is not
// "disabled" and makes newHandler panic, so a forgotten configuration
// cannot silently turn authentication off.
type authConfig struct {
	configured bool
	enabled    bool
	digest     [sha256.Size]byte
}

// authDisabled is the only way to obtain a configuration that serves
// requests without an API token.
func authDisabled() authConfig {
	return authConfig{configured: true}
}

// newAuthConfig builds the configuration for a token returned by
// apiauth.LoadToken. Only the SHA-256 digest is kept, so comparisons are
// constant-time over fixed-length values and the token itself is not
// retained in the handler.
func newAuthConfig(token string, enabled bool) authConfig {
	if !enabled {
		return authDisabled()
	}

	return authConfig{
		configured: true,
		enabled:    true,
		digest:     sha256.Sum256([]byte(token)),
	}
}

// envAuthMode is the Controller-only opt-out of API authentication. The
// only accepted value is authModeDisabled; the CLI never reads it.
const (
	envAuthMode      = "ATLAS_API_AUTH"
	authModeDisabled = "disabled"
)

// Authentication configuration errors. Their text never contains a
// configured value.
var (
	errTokenMissing = errors.New(apiauth.EnvToken + " is not set; generate one with `openssl rand -hex 32`, " +
		"or set " + envAuthMode + "=" + authModeDisabled + " to run without authentication (not recommended)")
	errAuthModeInvalid = errors.New("invalid " + envAuthMode + ": the only accepted value is " +
		authModeDisabled + "; unset it to require " + apiauth.EnvToken)
	errAuthAmbiguous = errors.New(apiauth.EnvToken + " is set and " + envAuthMode + "=" + authModeDisabled +
		"; set only one of them")
)

// loadAuthConfig reads the API authentication settings through lookup
// (normally os.LookupEnv). Authentication fails closed: a valid
// ATLAS_API_TOKEN is required unless ATLAS_API_AUTH=disabled is set
// explicitly, and setting both is refused as ambiguous. An empty variable
// counts as unset. Its error never contains a configured value.
func loadAuthConfig(lookup func(string) (string, bool)) (authConfig, error) {
	mode, _ := lookup(envAuthMode)
	token, _ := lookup(apiauth.EnvToken)

	switch mode {
	case "":
	case authModeDisabled:
		if token != "" {
			return authConfig{}, errAuthAmbiguous
		}
		return authDisabled(), nil
	default:
		return authConfig{}, errAuthModeInvalid
	}

	if token == "" {
		return authConfig{}, errTokenMissing
	}

	token, enabled, err := apiauth.LoadToken(lookup)
	if err != nil {
		return authConfig{}, err
	}
	if !enabled {
		// Unreachable: the token was set above. Fail closed regardless.
		return authConfig{}, errTokenMissing
	}

	return newAuthConfig(token, true), nil
}

// matches reports, in constant time, whether token is the configured one.
func (a authConfig) matches(token string) bool {
	provided := sha256.Sum256([]byte(token))
	return subtle.ConstantTimeCompare(provided[:], a.digest[:]) == 1
}

// newServer builds the Controller's HTTP server. main uses it, so tests
// can prove the served handler is the hardened one and the bind address
// stays on loopback. proxyPort is the proxy's published host port (from
// ATLAS_PROXY_ADDR via controllerConfig); zero selects the default, 8080.
//
// syncer is the proxy syncer main runs in the background; handlers
// trigger it after application changes.
//
// It panics on a listenAddr not built by loadListenAddr or
// defaultListenAddr; that is a programming error caught at startup.
func newServer(addr listenAddr, proxyPort uint16, manager AppManager, auth authConfig, syncer *proxySyncer) *http.Server {
	// Re-check the loopback rules here so a listenAddr built by hand
	// inside this package can never bind a non-loopback or all-interfaces
	// address (an empty Addr would mean ":http").
	if !controladdr.ValidListenAddr(addr.addr) {
		panic("controller: listenAddr must come from loadListenAddr or defaultListenAddr")
	}

	// stopping is canceled when Shutdown starts (the drain), not at the
	// later forced Close: uncommitted redeploys then roll back at once
	// instead of waiting out the drain (ADR-0005, ADR-0009 SC3).
	stopping, beginShutdown := context.WithCancel(context.Background())

	server := &http.Server{
		Addr:    addr.addr,
		Handler: newHandlerReserving(manager, auth, syncer, reservedHostPortsFor(addr, proxyPort), stopping),
		// ReadHeaderTimeout and ReadTimeout bound slow-header and
		// slow-body clients (S-18). ReadTimeout is a per-request read
		// deadline, not a connection lifetime: it is renewed for each
		// request and does not limit response time.
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		// IdleTimeout closes idle keep-alive connections. There is no
		// WriteTimeout: POST /deploy/stream streams for up to 5 minutes.
		IdleTimeout: 120 * time.Second,
	}
	server.RegisterOnShutdown(beginShutdown)
	return server
}

// newHandler (or newHandlerWithSyncer) is the only constructor for the
// Controller's HTTP handler.
// It wraps the router with request hardening and then API token
// authentication, so that every route, including /health and unknown
// paths, is checked before routing and before any body is read. The local
// request checks run first, so a forged Host or a browser Origin is
// refused with 403 whether or not a valid token is sent. main must serve
// newHandler (through newServer), never newRouter directly.
func newHandler(manager AppManager, auth authConfig) http.Handler {
	return newHandlerWithSyncer(manager, auth, newProxySyncer(context.Background(), manager))
}

// newHandlerWithSyncer is newHandler with an explicit proxy syncer, so
// the served handler shares the syncer that main runs in the background.
// It reserves the default listen and proxy ports; its redeploys are never
// canceled by a shutdown signal.
func newHandlerWithSyncer(manager AppManager, auth authConfig, syncer *proxySyncer) http.Handler {
	return newHandlerReserving(manager, auth, syncer, reservedHostPortsFor(defaultListenAddr(), 0), context.Background())
}

// newHandlerReserving is newHandlerWithSyncer with the host ports deploy
// specs may not publish and the server's shutdown signal; newServer
// passes those of its listen address and its own signal.
func newHandlerReserving(manager AppManager, auth authConfig, syncer *proxySyncer, reserved reservedHostPorts, stopping context.Context) http.Handler {
	return requireLocalRequest(requireAPIToken(auth, newRouterReserving(manager, syncer, reserved, stopping)))
}

// requireAPIToken rejects requests without the configured API token. When
// authentication is enabled it applies to every path, with no exemptions.
// Only a single "Authorization: Bearer <token>" header is accepted; the
// query string and Proxy-Authorization are never consulted. It runs before
// routing, so the request body is never read for a rejected request.
//
// It panics on a configuration not built by newAuthConfig, loadAuthConfig
// or authDisabled; that is a programming error caught at startup.
func requireAPIToken(auth authConfig, next http.Handler) http.Handler {
	if !auth.configured {
		panic("controller: authConfig must come from newAuthConfig, loadAuthConfig or authDisabled")
	}

	if !auth.enabled {
		return next
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, ok := apiauth.ParseBearer(r.Header.Values("Authorization"))
		if !ok || !auth.matches(token) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="atlas"`)
			w.Header().Set("Cache-Control", "no-store")
			rejectRequest(w, r, "auth", http.StatusUnauthorized, "unauthorized")
			return
		}

		next.ServeHTTP(w, r)
	})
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
// and redeploy endpoints always require it.
func requiresJSONContentType(r *http.Request) bool {
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		return false
	}

	if r.Method == http.MethodPost &&
		(r.URL.Path == "/deploy" || r.URL.Path == "/deploy/stream" || r.URL.Path == "/redeploy/stream") {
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
