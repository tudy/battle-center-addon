package mode

import (
	"encoding/json"
	"net/http"

	"github.com/tudy/tuditek-hub/core/store"
)

// Routes serves GET /v1/mode. Register it on the mux that sync.Routes guards, so the Bearer token covers it.
func Routes(mux *http.ServeMux, s *store.Store) {
	mux.HandleFunc("GET /v1/mode", func(w http.ResponseWriter, r *http.Request) {
		m, _, err := Current(s)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{"mode": m})
	})
}
