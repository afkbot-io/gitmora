package httpapi_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"workgraph.local/platform/internal/identity/domain"
	"workgraph.local/platform/internal/transport/httpapi"
)

type passwordIdentityFixture struct {
	identityFixture
	attempts int
}

func (i *passwordIdentityFixture) Config() domain.Config {
	return domain.Config{PublicURL: "https://workgraph.internal", PasswordEnabled: true}
}

func (i *passwordIdentityFixture) PasswordLogin(_ context.Context, username string, password []byte, _ string) (domain.Login, error) {
	i.attempts++
	if username != "engineer" || string(password) != "correct fixture passphrase" {
		return domain.Login{}, domain.ErrLogin
	}
	return domain.Login{Session: i.session, Cookie: i.cookie, CSRF: i.csrf}, nil
}

func TestPasswordLoginRequiresSameOriginAndSetsBrowserCookies(t *testing.T) {
	cookie, _ := domain.NewSecret(domain.SessionPrefix)
	csrf, _ := domain.NewSecret(domain.CSRFPrefix)
	id := &passwordIdentityFixture{identityFixture: identityFixture{
		cookie: cookie, csrf: csrf, session: domain.Session{ExpiresAt: time.Now().Add(time.Hour)},
	}}
	handler := httpapi.NewHandler(httpapi.Config{Identity: id, Captures: &capture{}, Authenticator: auth{}, Ready: func(context.Context) error { return nil }})
	origin := id.Config().PublicURL
	const body = `{"username":"engineer","password":"correct fixture passphrase"}`
	post := func(body, site string, origins ...string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/v1/auth/login", strings.NewReader(body))
		for _, value := range origins {
			r.Header.Add("Origin", value)
		}
		r.Header.Set("Sec-Fetch-Site", site)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	for _, rejected := range []*httptest.ResponseRecorder{
		post(body, "same-origin"),
		post(body, "cross-site", origin),
		post(body, "same-origin", origin, origin),
		post(body, "same-origin", "https://other.invalid"),
	} {
		if rejected.Code != 403 || len(rejected.Result().Cookies()) != 0 {
			t.Fatal("foreign origin accepted", rejected.Code)
		}
	}
	duplicate := post(`{"username":"engineer","username":"other","password":"correct fixture passphrase"}`, "same-origin", origin)
	if duplicate.Code != 422 || id.attempts != 0 {
		t.Fatal("invalid origin or body reached authentication", duplicate.Code, id.attempts)
	}
	wrong := post(`{"username":"engineer","password":"incorrect fixture passphrase"}`, "same-origin", origin)
	if wrong.Code != 401 || !strings.Contains(wrong.Body.String(), "invalid_login") || len(wrong.Result().Cookies()) != 0 {
		t.Fatal("invalid password response", wrong.Code)
	}
	success := post(body, "same-origin", origin)
	if success.Code != 200 || success.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("password response", success.Code)
	}
	cookies := success.Result().Cookies()
	if len(cookies) != 2 || cookies[0].Name != "__Host-workgraph_session" || !cookies[0].HttpOnly ||
		cookies[1].Name != "__Host-workgraph_csrf" || cookies[1].HttpOnly {
		t.Fatal("expected browser session and CSRF cookies")
	}
	for _, cookie := range cookies {
		if !cookie.Secure || cookie.Path != "/" || cookie.Domain != "" || cookie.SameSite != http.SameSiteLaxMode {
			t.Fatal("unsafe browser cookie settings")
		}
	}
	if strings.Contains(success.Body.String(), cookie) || strings.Contains(success.Body.String(), csrf) {
		t.Fatal("browser proofs in JSON response")
	}
	info := httptest.NewRecorder()
	handler.ServeHTTP(info, httptest.NewRequest(http.MethodGet, "/v1/auth/config", nil))
	if info.Code != 200 || !strings.Contains(info.Body.String(), `"password_enabled":true`) || !strings.Contains(info.Body.String(), `"enabled":false`) {
		t.Fatal("local login discovery:", info.Body.String())
	}
}
