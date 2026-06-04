package handler

import (
	"crypto/subtle"
	"net/http"
)

// RequireBearerToken wraps next with static bearer-token authentication.
//
// When token is empty, authentication is disabled and next is returned
// unwrapped — the caller is expected to warn loudly at startup. This preserves
// the zero-config self-host experience while making it explicit that an
// unauthenticated server must never face an untrusted network.
//
// The comparison is constant-time so a wrong token can't be recovered by timing.
func RequireBearerToken(token string, next http.Handler) http.Handler {
	if token == "" {
		return next
	}
	want := []byte("Bearer " + token)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := []byte(r.Header.Get("Authorization"))
		if subtle.ConstantTimeCompare(got, want) != 1 {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}
