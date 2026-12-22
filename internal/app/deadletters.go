package app

import (
	"encoding/json"
	"net"
	"net/http"

	"github.com/nats-io/nats.go/jetstream"

	"github.com/adnek-com/adnek/internal/queue"
)

// deadLetterHandler serves the queue's dead letters on the internal port for `adnek dead-letters` run inside the
// container: embedded NATS opens no port the CLI could dial. GET lists them, DELETE purges them. Only loopback callers
// are served: the internal port has no authentication and other containers on its network may reach it.
func deadLetterHandler(js jetstream.JetStream) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if host, _, err := net.SplitHostPort(r.RemoteAddr); err != nil || !net.ParseIP(host).IsLoopback() {
			http.Error(w, "loopback only", http.StatusForbidden)
			return
		}
		var (
			v   any
			err error
		)
		switch r.Method {
		case http.MethodGet:
			v, err = queue.ListDeadLetters(r.Context(), js)
		case http.MethodDelete:
			var n uint64
			n, err = queue.PurgeDeadLetters(r.Context(), js)
			v = map[string]uint64{"purged": n}
		default:
			w.Header().Set("Allow", "GET, DELETE")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	})
}
