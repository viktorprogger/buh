package middleware

import (
	"net/http"
	"strings"

	"buh/internal/auth"
)

// RequireAccountant redirects to /login if the session is not an accountant session.
func RequireAccountant(sm *auth.SessionManager, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sess, ok := sm.Get(r)
		if !ok {
			if writeAsyncAuthStatus(w, r, http.StatusUnauthorized) {
				return
			}
			http.Redirect(w, r, "/login", http.StatusFound)
			return
		}
		if sess.UserType != auth.UserTypeAccountant {
			if writeAsyncAuthStatus(w, r, http.StatusForbidden) {
				return
			}
			http.Redirect(w, r, "/login", http.StatusFound)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// RequireEntrepreneur redirects to /login if the session is not an entrepreneur session.
func RequireEntrepreneur(sm *auth.SessionManager, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sess, ok := sm.Get(r)
		if !ok {
			if writeAsyncAuthStatus(w, r, http.StatusUnauthorized) {
				return
			}
			http.Redirect(w, r, "/login", http.StatusFound)
			return
		}
		if sess.UserType != auth.UserTypeEntrepreneur {
			if writeAsyncAuthStatus(w, r, http.StatusForbidden) {
				return
			}
			http.Redirect(w, r, "/login", http.StatusFound)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func writeAsyncAuthStatus(w http.ResponseWriter, r *http.Request, status int) bool {
	if !isAsyncRequest(r) {
		return false
	}
	w.WriteHeader(status)
	return true
}

func isAsyncRequest(r *http.Request) bool {
	return strings.EqualFold(r.Header.Get("X-Requested-With"), "XMLHttpRequest") ||
		strings.EqualFold(r.Header.Get("HX-Request"), "true")
}
