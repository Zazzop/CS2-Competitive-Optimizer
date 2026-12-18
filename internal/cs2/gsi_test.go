package cs2

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

var timeZero = time.Unix(0, 0)

func mustJSON(t *testing.T, s string, v any) {
	t.Helper()
	if err := json.Unmarshal([]byte(s), v); err != nil {
		t.Fatal(err)
	}
}

func TestGSIHandlerAuth(t *testing.T) {
	got := 0
	h := GSIHandler("secret", &GSITracker{}, func([]byte, GSIPayload, []GSIEvent) { got++ })
	post := func(body, remote string) int {
		r := httptest.NewRequest(http.MethodPost, "/gsi", strings.NewReader(body))
		r.RemoteAddr = remote
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	if c := post(`{"auth":{"token":"secret"},"map":{"name":"de_dust2"}}`, "127.0.0.1:5000"); c != 200 {
		t.Fatalf("valid post = %d", c)
	}
	if c := post(`{"auth":{"token":"wrong"}}`, "127.0.0.1:5000"); c != http.StatusUnauthorized {
		t.Fatalf("bad token = %d", c)
	}
	if c := post(`{"auth":{"token":"secret"}}`, "192.168.1.5:5000"); c != http.StatusForbidden {
		t.Fatalf("non-loopback = %d", c)
	}
	if c := post(`not json`, "127.0.0.1:5000"); c != http.StatusBadRequest {
		t.Fatalf("bad json = %d", c)
	}
	if got != 1 {
		t.Fatalf("sink calls = %d", got)
	}
}
