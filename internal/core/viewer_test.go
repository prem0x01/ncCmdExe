package core

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestLocalHostOnly(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) })
	h := localHostOnly(ok)
	for host, want := range map[string]int{
		"localhost:7070":      200,
		"127.0.0.1:7070":      200,
		"[::1]:7070":          200,
		"localhost":           200,
		"evil.example.com":    403,
		"evil.example.com:80": 403,
		"192.168.1.20:7070":   403,
		"":                    403,
	} {
		req := httptest.NewRequest("GET", "/", nil)
		req.Host = host
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Errorf("Host %q: got %d, want %d", host, rec.Code, want)
		}
	}
}
