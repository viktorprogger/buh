package entrepreneur

import (
	"errors"
	"net/http"

	"buh/internal/entrepreneuruser"
	"buh/internal/i18n"
	"buh/internal/web/shared"
)

func (h *Handler) handlePersonal(w http.ResponseWriter, r *http.Request) {
	id, ok := h.entrepreneurUserFromSession(r)
	if !ok {
		h.renderError(w, r, http.StatusForbidden)
		return
	}
	data := map[string]any{}
	if r.Method == http.MethodPost {
		user, err := h.entrepreneurUsers.FindByID(r.Context(), id)
		if err != nil {
			h.renderPersonal(w, r, data, i18n.FromContext(r.Context()).T("personal.error_server"))
			return
		}
		err = shared.ChangePassword(
			r.FormValue("current_password"), r.FormValue("new_password"), r.FormValue("confirm_password"),
			func(password string) error { return entrepreneuruser.CheckPassword(user, password) },
			func(password string) error { return h.entrepreneurUsers.UpdatePasswordHash(r.Context(), id, password) },
		)
		if err != nil {
			h.renderPersonal(w, r, data, personalError(i18n.FromContext(r.Context()), err))
			return
		}
		data["Success"] = i18n.FromContext(r.Context()).T("personal.success")
	}
	h.renderPersonal(w, r, data, "")
}

func personalError(l *i18n.Localizer, err error) string {
	switch {
	case errors.Is(err, shared.ErrPasswordRequired):
		return l.T("personal.error_required")
	case errors.Is(err, shared.ErrPasswordTooShort):
		return l.T("personal.error_short")
	case errors.Is(err, shared.ErrPasswordMismatch):
		return l.T("personal.error_mismatch")
	case errors.Is(err, shared.ErrPasswordCurrent):
		return l.T("personal.error_current")
	default:
		return l.T("personal.error_server")
	}
}

func (h *Handler) renderPersonal(w http.ResponseWriter, r *http.Request, data map[string]any, errMsg string) {
	if errMsg != "" {
		data["Error"] = errMsg
	}
	shared.RenderTemplate(w, r, h.tmpl.EntrepreneurPersonal, data)
}
