// Package httpx holds HTTP primitives shared by the host and project page.
package httpx

import (
	"crypto/sha256"
	"crypto/subtle"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

const (
	// MinSecretLength applies to passwords and metrics tokens.
	MinSecretLength = 20
	longestHook     = 2 << 20

	IdleTimeout    = 2 * time.Minute
	MaxHeaderBytes = 16 << 10
)

// CheckPassword permits an empty password for a listener that requires loopback.
func CheckPassword(password, variable string) error {
	if password != "" && len(password) < MinSecretLength {
		return fmt.Errorf("%s needs at least %d characters", variable, MinSecretLength)
	}
	return nil
}

// Listen opens a TCP listener, allowing a passwordless server only on loopback.
func Listen(addr, password, variable string) (net.Listener, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	if password == "" && !Loopback(host) {
		return nil, fmt.Errorf("%q can be reached from other machines, so set %s or use 127.0.0.1", addr, variable)
	}
	return net.Listen("tcp", addr)
}

// Loopback reports whether host is localhost or a loopback IP address.
func Loopback(host string) bool {
	ip := net.ParseIP(host)
	return host == "localhost" || ip != nil && ip.IsLoopback()
}

// LoopbackHost also accepts the form with a port used in an HTTP Host header.
func LoopbackHost(host string) bool {
	name, _, err := net.SplitHostPort(host)
	return Loopback(host) || err == nil && Loopback(name)
}

// SameSecret compares secrets in constant time after hashing them.
func SameSecret(a, b string) bool {
	x, y := sha256.Sum256([]byte(a)), sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(x[:], y[:]) == 1
}

// RequirePassword sends the shared Basic authentication challenge.
func RequirePassword(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", `Basic realm="trib", charset="UTF-8"`)
	http.Error(w, "wrong or missing password", http.StatusUnauthorized)
}

// PageHeaders sets the common headers for the pages. Each page supplies its form policy.
func PageHeaders(h http.Header, formAction string) {
	h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; connect-src 'self'; base-uri 'none'; form-action "+formAction+"; frame-ancestors 'none'")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "no-store")
}

// ReadWebhook limits the request body and extracts the headers passed to a forge adapter.
func ReadWebhook(w http.ResponseWriter, r *http.Request) (map[string]string, []byte, error) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, longestHook))
	if err != nil {
		return nil, nil, err
	}
	headers := make(map[string]string, len(r.Header))
	for name, values := range r.Header {
		if name = strings.ToLower(name); name != "authorization" && name != "cookie" && len(values) != 0 {
			headers[name] = values[0]
		}
	}
	return headers, body, nil
}

// Secure reports whether a browser asked over https, if need be through a proxy.
func Secure(r *http.Request) bool {
	return r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https"
}

// Home is the address that a browser has the page at.
func Home(r *http.Request) string {
	if Secure(r) {
		return "https://" + r.Host
	}
	return "http://" + r.Host
}
