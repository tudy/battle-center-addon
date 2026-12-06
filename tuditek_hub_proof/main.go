// Throwaway proof: a hub that serves one card to a web page.
// Passes when a phone on mobile data, over Tailscale, shows the card in under 2 s with the hub under 50 MB.
// shortcut: no sign-in and no data; it only reports its own health. Replaced by the real hub in stage 1a.
package main

import (
	"bufio"
	"embed"
	"encoding/json"
	"io/fs"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

//go:embed web
var web embed.FS

type Card struct {
	Kind  string            `json:"kind"` // one of the four designs: list, control, message, chart
	Lane  string            `json:"lane"` // now, today, log
	Title string            `json:"title"`
	Body  string            `json:"body"`
	Facts map[string]string `json:"facts"`
	At    time.Time         `json:"at"`
}

// rssMB reads resident memory from /proc; 0 where /proc is missing.
func rssMB() float64 {
	f, err := os.Open("/proc/self/status")
	if err != nil {
		return 0
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if v, ok := strings.CutPrefix(sc.Text(), "VmRSS:"); ok {
			kb, _ := strconv.Atoi(strings.TrimSuffix(strings.TrimSpace(v), " kB"))
			return float64(kb) / 1024
		}
	}
	return 0
}

func Handler(started time.Time) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/cards", func(w http.ResponseWriter, r *http.Request) {
		up := time.Since(started).Round(time.Second)
		card := Card{
			Kind: "message", Lane: "today", Title: "Hub is up",
			Body: "Served by the TudiTek hub proof.",
			Facts: map[string]string{
				"Up for": up.String(),
				"Memory": strconv.FormatFloat(rssMB(), 'f', 1, 64) + " MB",
			},
			At: time.Now().UTC(),
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		json.NewEncoder(w).Encode([]Card{card})
	})
	static, _ := fs.Sub(web, "web")
	mux.Handle("GET /", http.FileServerFS(static))
	return mux
}

func main() {
	addr := ":" + envOr("PORT", "8098")
	log.Printf("TudiTek hub proof on %s", addr)
	log.Fatal(http.ListenAndServe(addr, Handler(time.Now())))
}

func envOr(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}
