package httpapi

import (
	"errors"
	"net/http"

	"workgraph.local/platform/internal/identity/domain"
	"workgraph.local/platform/internal/jsonwire"
)

func passwordLogin(c Config) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if c.Identity == nil || !c.Identity.Config().PasswordEnabled {
			writeError(w, 503, "identity_unavailable", "Password sign-in is disabled")
			return
		}
		config := c.Identity.Config()
		if !sameIdentityOrigin(r, config.PublicURL) || len(r.Header.Values("Authorization")) != 0 {
			writeError(w, 403, "csrf_rejected", "A same-origin login request is required")
			return
		}
		if r.URL.RawQuery != "" || r.URL.ForceQuery {
			identityError(w, domain.ErrInvalid)
			return
		}
		raw, ok := forgeBody(w, r, 8192)
		if !ok {
			return
		}
		defer clear(raw)
		var input struct {
			Username string `json:"username"`
			Password string `json:"password"`
		}
		if jsonwire.DecodeObject(raw, &input) != nil {
			identityError(w, domain.ErrInvalid)
			return
		}
		password := []byte(input.Password)
		defer clear(password)
		sessionName, _, _ := config.CookieNames()
		old, _ := identityCookie(r, sessionName)
		login, err := c.Identity.PasswordLogin(r.Context(), input.Username, password, old)
		switch {
		case errors.Is(err, domain.ErrLogin):
			writeError(w, 401, "invalid_login", "Incorrect username or password")
		case errors.Is(err, domain.ErrPasswordRate):
			w.Header().Set("Retry-After", "60")
			writeError(w, 429, "password_rate_limited", "Too many sign-in attempts")
		case err != nil:
			identityError(w, err)
		case !identityLoginCookies(w, config, login):
			identityError(w, domain.ErrLogin)
		default:
			writeJSON(w, 200, map[string]bool{"logged_in": true})
		}
	}
}
