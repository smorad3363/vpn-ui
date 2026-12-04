package web

import (
    "net/http"
    "net/http/httptest"
    "testing"

    "github.com/gin-contrib/sessions"
    "github.com/gin-contrib/sessions/cookie"
    "github.com/gin-gonic/gin"
)

func TestVPNUICompatibleSessionCookie(t *testing.T) {
    gin.SetMode(gin.TestMode)
    r := gin.New()
    store := cookie.NewStore([]byte("test-secret-32-bytes-for-session"))
    store.Options(sessions.Options{Path: "/", HttpOnly: true})
    r.Use(sessions.Sessions(sessionCookieName, store))
    r.POST("/login", func(c *gin.Context) {
        s := sessions.Default(c)
        s.Set("test-user", "authenticated")
        if err := s.Save(); err != nil {
            t.Errorf("save session: %v", err)
            c.Status(http.StatusInternalServerError)
            return
        }
        c.Status(http.StatusOK)
    })
    r.GET("/panel/api/inbounds/list", func(c *gin.Context) {
        if sessions.Default(c).Get("test-user") != "authenticated" {
            c.Status(http.StatusUnauthorized)
            return
        }
        c.Status(http.StatusOK)
    })
    login := httptest.NewRecorder()
    r.ServeHTTP(login, httptest.NewRequest(http.MethodPost, "/login", nil))
    if login.Code != http.StatusOK { t.Fatalf("login status: %d", login.Code) }
    var token *http.Cookie
    for _, c := range login.Result().Cookies() {
        if c.Name == "vpn-ui" { token = c }
        if c.Name == "stargate-ui" { t.Fatal("incompatible session cookie emitted") }
    }
    if token == nil || token.Value == "" || !token.HttpOnly { t.Fatal("missing usable vpn-ui session cookie") }
    req := httptest.NewRequest(http.MethodGet, "/panel/api/inbounds/list", nil)
    req.AddCookie(token)
    w := httptest.NewRecorder()
    r.ServeHTTP(w, req)
    if w.Code != http.StatusOK { t.Fatalf("cookie replay status: %d", w.Code) }
}
