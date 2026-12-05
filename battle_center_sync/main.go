package main

import (
	"crypto/subtle"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// haAuth accepts a header if Home Assistant accepts the same Bearer token.
// Good answers are cached for 5 minutes so each sync costs HA nothing.
func haAuth(haURL string) func(string) bool {
	var mu sync.Mutex
	ok := map[string]time.Time{}
	client := &http.Client{Timeout: 5 * time.Second}
	return func(auth string) bool {
		mu.Lock()
		until, hit := ok[auth]
		mu.Unlock()
		if hit && time.Now().Before(until) {
			return true
		}
		good := false
		for _, u := range strings.Fields(haURL) { // first address that answers decides
			req, _ := http.NewRequest("GET", u+"/api/", nil)
			req.Header.Set("Authorization", auth)
			r, err := client.Do(req)
			if err != nil {
				continue
			}
			r.Body.Close()
			good = r.StatusCode == 200
			break
		}
		if !good {
			return false
		}
		mu.Lock()
		for k, t := range ok { // drop expired tokens so the map stays small
			if time.Now().After(t) {
				delete(ok, k)
			}
		}
		ok[auth] = time.Now().Add(5 * time.Minute)
		mu.Unlock()
		return true
	}
}

// Handler accepts the add-on's own token (if set) or any token Home Assistant accepts (if haURL is set).
func Handler(s *Store, token, haURL string) http.Handler {
	want := []byte("Bearer " + token)
	check := haAuth(haURL)
	allowed := func(auth string) bool {
		if token != "" && subtle.ConstantTimeCompare([]byte(auth), want) == 1 {
			return true
		}
		return haURL != "" && len(auth) > 7 && strings.HasPrefix(auth, "Bearer ") && check(auth)
	}
	reply := func(w http.ResponseWriter, v any, err error) {
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(v)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/changes", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Changes []Change `json:"changes"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<20)).Decode(&body); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		seq, err := s.Add(body.Changes)
		reply(w, map[string]int64{"seq": seq}, err)
	})
	mux.HandleFunc("GET /v1/changes", func(w http.ResponseWriter, r *http.Request) {
		since, _ := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)
		cs, seq, err := s.Since(since)
		reply(w, map[string]any{"seq": seq, "changes": cs}, err)
	})
	mux.HandleFunc("GET /v1/tasks", func(w http.ResponseWriter, r *http.Request) {
		ts, err := s.Tasks()
		reply(w, ts, err)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !allowed(r.Header.Get("Authorization")) {
			http.Error(w, "unauthorized", 401)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func main() {
	var opts struct {
		Token string `json:"token"`
	}
	b, err := os.ReadFile(env("OPTIONS_PATH", "/data/options.json"))
	if err == nil {
		err = json.Unmarshal(b, &opts)
	}
	if err != nil {
		log.Fatal(err)
	}
	// Inside HA the add-on checks the app's sign-in with Home Assistant itself: default port 8123, or 80 if HA was moved there.
	haURL := env("HA_URL", "http://homeassistant:8123 http://homeassistant")
	s, err := OpenStore(env("DB_PATH", "/data/sync.db"))
	if err != nil {
		log.Fatal(err)
	}
	log.Fatal(http.ListenAndServe(":8099", Handler(s, opts.Token, haURL)))
}
