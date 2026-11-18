package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"buh/internal/auth"
)

func TestRequireAccountantKeepsBrowserRedirectsAndUsesAsyncAuthStatuses(t *testing.T) {
	manager := testSessionManager()
	handler := RequireAccountant(manager, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))

	tests := []struct {
		name       string
		session    *auth.Session
		async      bool
		wantStatus int
	}{
		{name: "browser without session redirects", wantStatus: http.StatusFound},
		{name: "async without session is unauthorized", async: true, wantStatus: http.StatusUnauthorized},
		{name: "browser with wrong role redirects", session: sessionPtr(auth.UserTypeEntrepreneur), wantStatus: http.StatusFound},
		{name: "async with wrong role is forbidden", session: sessionPtr(auth.UserTypeEntrepreneur), async: true, wantStatus: http.StatusForbidden},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/a/", nil)
			if tt.async {
				req.Header.Set("X-Requested-With", "XMLHttpRequest")
			}
			if tt.session != nil {
				addSessionCookie(t, manager, req, *tt.session)
			}
			recorder := httptest.NewRecorder()

			handler.ServeHTTP(recorder, req)

			if recorder.Code != tt.wantStatus {
				t.Fatalf("status=%d, want %d", recorder.Code, tt.wantStatus)
			}
			if tt.wantStatus == http.StatusFound && recorder.Header().Get("Location") != "/login" {
				t.Fatalf("Location=%q, want /login", recorder.Header().Get("Location"))
			}
			if tt.async && recorder.Header().Get("Location") != "" {
				t.Fatalf("async response unexpectedly redirected to %q", recorder.Header().Get("Location"))
			}
		})
	}
}

func TestRequireEntrepreneurUsesAsyncAuthStatuses(t *testing.T) {
	manager := testSessionManager()
	handler := RequireEntrepreneur(manager, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))

	tests := []struct {
		name       string
		session    *auth.Session
		wantStatus int
	}{
		{name: "missing session", wantStatus: http.StatusUnauthorized},
		{name: "wrong role", session: sessionPtr(auth.UserTypeAccountant), wantStatus: http.StatusForbidden},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/e/", nil)
			req.Header.Set("HX-Request", "true")
			if tt.session != nil {
				addSessionCookie(t, manager, req, *tt.session)
			}
			recorder := httptest.NewRecorder()

			handler.ServeHTTP(recorder, req)

			if recorder.Code != tt.wantStatus {
				t.Fatalf("status=%d, want %d", recorder.Code, tt.wantStatus)
			}
			if recorder.Header().Get("Location") != "" {
				t.Fatalf("async response unexpectedly redirected to %q", recorder.Header().Get("Location"))
			}
		})
	}
}

func testSessionManager() *auth.SessionManager {
	return auth.NewSessionManager(
		[]byte("01234567890123456789012345678901"),
		[]byte("12345678901234567890123456789012"),
	)
}

func sessionPtr(userType auth.UserType) *auth.Session {
	return &auth.Session{UserType: userType, UserID: "test-user"}
}

func addSessionCookie(t *testing.T, manager *auth.SessionManager, req *http.Request, session auth.Session) {
	t.Helper()
	response := httptest.NewRecorder()
	if err := manager.Set(response, session); err != nil {
		t.Fatal(err)
	}
	req.AddCookie(response.Result().Cookies()[0])
}
