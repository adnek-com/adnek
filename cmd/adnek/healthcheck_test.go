package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHealthcheck(t *testing.T) {
	for listen, want := range map[string]string{
		":8080": "http://127.0.0.1:8080/readyz", "0.0.0.0:9000": "http://127.0.0.1:9000/readyz",
		"[::]:8081": "http://127.0.0.1:8081/readyz", "bogus": "http://127.0.0.1:8080/readyz",
	} {
		if got := readyzURL(listen); got != want {
			t.Errorf("readyzURL(%q) = %q, want %q", listen, got, want)
		}
	}

	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }))
	defer srv.Close()
	t.Setenv("ADNEK_HTTP_ADDR", srv.Listener.Addr().String())
	if err := healthcheck(t.Context(), nil); err != nil {
		t.Errorf("ready server: %v", err)
	}
	status = http.StatusServiceUnavailable
	if err := healthcheck(t.Context(), nil); err == nil {
		t.Error("not-ready server: want error")
	}
	srv.Close()
	if err := healthcheck(t.Context(), nil); err == nil {
		t.Error("server down: want error")
	}
}
