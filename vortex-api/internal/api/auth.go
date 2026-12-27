package api

import (
	"crypto/sha256"
	"crypto/subtle"
	"net/http"
	"strings"
)

// RequireToken rejects requests that do not send the API token.
// An empty token turns the check off.
func RequireToken(token string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		if token == "" {
			return next
		}

		want := sha256.Sum256([]byte(token))
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			sent, isBearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")

			// Hashes have equal lengths, so the time taken does not reveal the token's length
			got := sha256.Sum256([]byte(sent))
			if !isBearer || subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
				w.Header().Set("WWW-Authenticate", "Bearer")
				WriteError(w, http.StatusUnauthorized, "Missing or wrong API token", nil)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
