package main

import (
	"crypto/subtle"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"strconv"
)

func Handler(s *Store, token string) http.Handler {
	want := []byte("Bearer " + token)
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
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), want) != 1 {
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
	if err != nil || opts.Token == "" {
		log.Fatal("set a token in the add-on options")
	}
	s, err := OpenStore(env("DB_PATH", "/data/sync.db"))
	if err != nil {
		log.Fatal(err)
	}
	log.Fatal(http.ListenAndServe(":8099", Handler(s, opts.Token)))
}
