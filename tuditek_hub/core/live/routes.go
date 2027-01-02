package live

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/tudy/tuditek-hub/core/auth"
)

// Routes mounts the line and the alert calls (contract/live parts 1 and 2). Register it on the mux that sync.Routes guards:
// that refuses strangers, and a read-only key everything but the line.
func Routes(mux *http.ServeMux, l *Live) {
	mux.HandleFunc("GET /v1/live", l.serve)
	// own answers with the device whose key it is; alerts and push lines belong to devices, not to the setup token or a sign-in.
	own := func(do func(w http.ResponseWriter, r *http.Request, id string)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			id, ok := l.c.Devices.Who(auth.Bearer(r))
			if !ok {
				http.Error(w, "only a device's own key may do this", http.StatusForbidden)
				return
			}
			do(w, r, id)
		}
	}
	mux.HandleFunc("PUT /v1/live/push", own(l.setPush))
	mux.HandleFunc("GET /v1/live/push", own(l.push))
	mux.HandleFunc("DELETE /v1/live/push", own(l.dropPush))
	mux.HandleFunc("GET /v1/live/alerts", own(l.list))
	mux.HandleFunc("POST /v1/live/alerts/{id}/take", own(l.take))
	mux.HandleFunc("POST /v1/live/used", own(l.used))
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func (l *Live) setPush(w http.ResponseWriter, r *http.Request, id string) {
	var body struct{ As, Service string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body); err != nil {
		http.Error(w, `send {"as": "phone", "service": "mobile_app_..."}`, http.StatusBadRequest)
		return
	}
	if !kind(body.As) || !services.MatchString(body.Service) {
		http.Error(w, "service is the phone's own: mobile_app_ and its name", http.StatusUnprocessableEntity)
		return
	}
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	d := l.device(id)
	if d.Service != body.Service {
		d.Service, d.Proven, d.Nudged, d.Answered = body.Service, false, 0, 0
	}
	d.As = body.As
	l.nudge(id, now) // to try it
	if l.save(now) != nil {
		http.Error(w, "could not save", http.StatusInternalServerError)
		return
	}
	l.wake()
	w.WriteHeader(http.StatusAccepted)
}

func (l *Live) push(w http.ResponseWriter, _ *http.Request, id string) {
	l.mu.Lock()
	d := device{}
	if got := l.st.Devices[id]; got != nil {
		d = *got
	}
	l.mu.Unlock()
	writeJSON(w, map[string]any{"service": d.Service, "proven": d.Proven, "nudged": d.Nudged, "answered": d.Answered})
}

func (l *Live) dropPush(w http.ResponseWriter, _ *http.Request, id string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if d := l.st.Devices[id]; d != nil && d.Service != "" {
		d.Service, d.Proven, d.Nudged, d.Answered = "", false, 0, 0
		if l.save(time.Now()) != nil {
			http.Error(w, "could not save", http.StatusInternalServerError)
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

func (l *Live) list(w http.ResponseWriter, r *http.Request, id string) {
	now := time.Now()
	l.mu.Lock()
	if d := l.st.Devices[id]; d != nil && r.URL.Query().Get("nudged") == "1" && d.Nudged > d.Answered {
		d.Answered, d.Proven = now.UnixMilli(), true
		for other, o := range l.st.Devices { // a push line is the device's that proved it last
			if other != id && o.Service == d.Service {
				o.Service, o.Proven = "", false
			}
		}
		_ = l.save(now) // not saved: the next nudge proves it again
	}
	l.st.answered(id)
	out := l.st.mine(id)
	l.mu.Unlock()
	l.wake()
	writeJSON(w, map[string]any{"now": now.UnixMilli(), "alerts": out})
}

func (l *Live) take(w http.ResponseWriter, r *http.Request, id string) {
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	ok, fresh := l.st.take(r.PathValue("id"), id, now)
	if !ok {
		http.Error(w, "somebody else has it, or it is gone", http.StatusConflict)
		return
	}
	if fresh {
		_ = l.save(now) // not saved: it rings now all the same, and at worst once more after a restart
	}
	writeJSON(w, struct{}{})
}

func (l *Live) used(w http.ResponseWriter, _ *http.Request, id string) {
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, ln := range l.lines {
		if d := l.st.Devices[id]; ln.v.Device == id && d != nil {
			d.Used = now.UnixMilli()
			if now.Sub(l.savedAt) >= time.Minute {
				_ = l.save(now)
			}
			l.wake()
			break
		}
	}
	w.WriteHeader(http.StatusNoContent)
}
