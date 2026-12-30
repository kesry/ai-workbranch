package server

import (
	"net/http/httptest"
	"testing"
)

func TestSessionCookie(t *testing.T) {
	secret := make([]byte, 32)
	for i := range secret {
		secret[i] = byte(i)
	}
	s := &Server{secret: secret}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/", nil)
	s.issueCookie(rec, req)
	resp := rec.Result()
	cookies := resp.Cookies()
	if len(cookies) != 1 {
		t.Fatalf("应签发一个 Cookie，得到 %d", len(cookies))
	}
	if !cookies[0].HttpOnly {
		t.Fatal("会话 Cookie 应为 HttpOnly")
	}
	r2 := httptest.NewRequest("GET", "/api/state", nil)
	r2.AddCookie(cookies[0])
	if !s.isAuthed(r2) {
		t.Fatal("签发的 Cookie 应通过校验")
	}
	cookies[0].Value += "x"
	r3 := httptest.NewRequest("GET", "/api/state", nil)
	r3.AddCookie(cookies[0])
	if s.isAuthed(r3) {
		t.Fatal("被篡改的 Cookie 不应通过校验")
	}
}
