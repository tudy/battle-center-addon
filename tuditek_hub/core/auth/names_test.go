package auth

import (
	"strings"
	"testing"
)

func TestDuplicateLiveNameRefused(t *testing.T) {
	_, mux, _ := newHub(t)
	enroll(t, mux, "pc")
	w := do(mux, "POST", "/v1/devices", setup, `{"name":"pc"}`)
	if w.Code != 409 {
		t.Fatalf("duplicate name: got %d, want 409", w.Code)
	}
	if !strings.Contains(w.Body.String(), "that name is taken: revoke the old device first") {
		t.Fatalf("duplicate name: wrong message %q", w.Body)
	}
}

func TestRevokedNameReusable(t *testing.T) {
	_, mux, _ := newHub(t)
	id, _ := enroll(t, mux, "tablet")
	do(mux, "DELETE", "/v1/devices/"+id, setup, "")
	enroll(t, mux, "tablet")
}

func TestBadNamesRefusedWithRule(t *testing.T) {
	_, mux, _ := newHub(t)
	long := strings.Repeat("a", 41)
	for _, name := range []string{"", "   ", long, "Phone", "my phone", "pc_1", "pc!"} {
		w := do(mux, "POST", "/v1/devices", setup, `{"name":"`+name+`"}`)
		if w.Code != 422 {
			t.Fatalf("name %q: got %d, want 422", name, w.Code)
		}
		if !strings.Contains(w.Body.String(), "lower-case letters, digits and hyphens") {
			t.Fatalf("name %q: message should give the rule, got %q", name, w.Body)
		}
	}
}

func TestNameAtLimitsAccepted(t *testing.T) {
	_, mux, _ := newHub(t)
	enroll(t, mux, "pc")
	enroll(t, mux, strings.Repeat("a", 40))
	enroll(t, mux, "tab-s10-2")
}
