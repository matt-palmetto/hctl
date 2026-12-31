package ha

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

func setup(t *testing.T, handler http.HandlerFunc) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" {
			t.Error("missing bearer authorization")
		}
		handler(w, r)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("HCTL_HA_URL", srv.URL+"/prefix/")
	t.Setenv("HCTL_HA_TOKEN", "test-token")
	t.Setenv("HCTL_HA_CONTROL", "")
	t.Setenv("HCTL_HA_ACCESS", "")
	t.Setenv("HCTL_CACHE_DIR", t.TempDir())
}

const snapshot = `[
 {"entity_id":"script.movie","state":"off"},
 {"entity_id":"sensor.temp","state":"unknown","attributes":{"unit_of_measurement":"°C"}},
 {"entity_id":"person.guest","state":"home"},
 {"entity_id":"light.desk","state":"unavailable","last_changed":"2026-01-01T12:00:00Z",
  "attributes":{"friendly_name":"Desk","access_token":"private"}}
]`

func TestHealthAndDiscovery(t *testing.T) {
	var calls atomic.Int32
	setup(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/prefix/api/states" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		calls.Add(1)
		fmt.Fprint(w, snapshot)
	})
	t.Setenv("HCTL_HA_CONTROL", "script.movie, switch.removed")
	var out bytes.Buffer
	if err := run(t.Context(), []string{"health", "--json"}, &out); err != nil {
		t.Fatal(err)
	}
	var got []State
	want := []State{
		{Entity: Entity{ID: "light.desk", Name: "Desk"}, State: "unavailable", LastChanged: "2026-01-01T12:00:00Z"},
		{Entity: Entity{ID: "sensor.temp"}, State: "unknown", Unit: "°C"},
		{Entity: Entity{ID: "switch.removed"}, State: "missing"},
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || !reflect.DeepEqual(got, want) || strings.Contains(out.String(), "private") {
		t.Fatalf("unexpected health response: %s", &out)
	}
	if err := Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	cache, err := LoadCache()
	if err != nil || !reflect.DeepEqual(cache, []Entity{{ID: "light.desk", Name: "Desk"}, {ID: "script.movie", Actions: []string{"run"}}, {ID: "sensor.temp"}}) {
		t.Fatalf("cache: %+v, %v", cache, err)
	}
	if calls.Load() != 2 {
		t.Fatalf("expected one request per read and offline cache, got %d", calls.Load())
	}
	out.Reset()
	if err := run(t.Context(), []string{"health", "light", "--json"}, &out); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || !reflect.DeepEqual(got, want[:1]) {
		t.Fatalf("unexpected domain health: %s", &out)
	}
	t.Setenv("HCTL_HA_CONTROL", "")
	if cache, err := LoadCache(); err != nil || len(cache) != 3 || len(cache[1].Actions) != 0 {
		t.Fatal("cached permissions survived revocation")
	}
	t.Setenv("HCTL_HA_TOKEN", "other")
	if _, err := LoadCache(); !os.IsNotExist(err) {
		t.Fatalf("shared cache across credentials: %v", err)
	}
}

func TestStatus(t *testing.T) {
	setup(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/prefix/api/states/light.desk":
			fmt.Fprint(w, `{"entity_id":"light.desk","state":"on"}`)
		case "/prefix/api/states":
			fmt.Fprint(w, snapshot)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	})
	for _, tc := range []struct{ filter, state string }{
		{"light.desk", "on"}, {"light", "unavailable"}, {"fan", ""},
	} {
		var out bytes.Buffer
		if err := run(t.Context(), []string{"status", tc.filter, "-j"}, &out); err != nil {
			t.Fatal(err)
		}
		var states []State
		if err := json.Unmarshal(out.Bytes(), &states); err != nil {
			t.Fatal(err)
		}
		if tc.state == "" {
			if strings.TrimSpace(out.String()) != "[]" {
				t.Fatal(out.String())
			}
		} else if len(states) != 1 || states[0].State != tc.state {
			t.Fatal(out.String())
		}
	}
}

func TestSyncPreservesCacheOnFailure(t *testing.T) {
	var calls atomic.Int32
	setup(t, func(w http.ResponseWriter, r *http.Request) {
		switch calls.Add(1) {
		case 1:
			fmt.Fprint(w, snapshot)
		case 2:
			fmt.Fprint(w, `[{"entity_id":"light.other","state":"on"}`)
		case 3:
			fmt.Fprint(w, `[]{}`)
		case 4:
			http.Error(w, "private", 401)
		case 5:
			http.Redirect(w, r, "/other", 302)
		default:
			t.Error("unexpected retry or redirect")
		}
	})
	if err := Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	for range 4 {
		if err := Sync(t.Context()); err == nil || strings.Contains(err.Error(), "private") {
			t.Fatalf("bad error: %v", err)
		}
		if cache, err := LoadCache(); err != nil || len(cache) != 3 {
			t.Fatalf("lost cache: %v %v", cache, err)
		}
	}
}

func TestExactServiceCalls(t *testing.T) {
	for _, tc := range []struct{ action, id, path string }{
		{"on", "light.desk", "light/turn_on"},
		{"off", "switch.plug", "switch/turn_off"},
		{"on", "fan.office", "fan/turn_on"},
		{"run", "script.movie", "script/turn_on"},
		{"run", "scene.evening", "scene/turn_on"},
	} {
		t.Run(tc.id, func(t *testing.T) {
			var calls atomic.Int32
			setup(t, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Method != "POST" || r.URL.Path != "/prefix/api/services/"+tc.path || r.Header.Get("Content-Type") != "application/json" {
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
				}
				var payload map[string]string
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || len(payload) != 1 || payload["entity_id"] != tc.id {
					t.Errorf("payload: %v", payload)
				}
				fmt.Fprint(w, "[]")
			})
			t.Setenv("HCTL_HA_CONTROL", tc.id)
			var out bytes.Buffer
			if err := run(t.Context(), []string{tc.action, tc.id, "--json"}, &out); err != nil {
				t.Fatal(err)
			}
			if calls.Load() != 1 || !strings.Contains(out.String(), "accepted") {
				t.Fatal(out.String())
			}
		})
	}
}

func TestRejectBeforeDispatch(t *testing.T) {
	setup(t, func(http.ResponseWriter, *http.Request) { t.Error("unexpected network request") })
	for _, args := range [][]string{
		{"run", "script.movie"}, {"raw", "lock/unlock"}, {"status", "light../x"}, {"status", "person.guest"},
		{"off", "light.desk", "all"}, {"run", "light.desk"}, {"on", "script.night"}, {"on", "light.*"}, {"on", "light.other"},
	} {
		t.Setenv("HCTL_HA_CONTROL", "light.desk,script.night")
		if err := run(t.Context(), args, io.Discard); err == nil {
			t.Errorf("accepted %v", args)
		}
	}
	for _, id := range []string{"light.*", "lock.door", "script.a/b", "all", "light.desk,"} {
		t.Setenv("HCTL_HA_CONTROL", id)
		if _, err := newClient(); err == nil {
			t.Errorf("accepted %q", id)
		}
	}
	t.Setenv("HCTL_HA_CONTROL", "")
	if err := run(t.Context(), []string{"on", "light.desk"}, io.Discard); err == nil {
		t.Error("write enabled by default")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := Sync(ctx); err == nil {
		t.Error("ignored cancellation")
	}
}

func TestVerifyOneSnapshot(t *testing.T) {
	var calls atomic.Int32
	setup(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != "GET" || r.URL.Path != "/prefix/api/states" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		fmt.Fprint(w, snapshot)
	})
	var out bytes.Buffer
	err := run(t.Context(), []string{"verify", "script.movie=off", "switch.gone=off", "light.desk=on", "--json"}, &out)
	if err == nil || !strings.Contains(err.Error(), "2 of 3") || calls.Load() != 1 {
		t.Fatalf("verification: %v, calls %d", err, calls.Load())
	}
	var got []check
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || len(got) != 3 || !got[0].Match || got[1].Actual != nil || got[2].Actual == nil || *got[2].Actual != "unavailable" {
		t.Fatalf("result: %s", out.String())
	}
	if err := run(t.Context(), []string{"verify", "script.movie=off"}, io.Discard); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"verify"}, {"verify", "light.desk="}, {"verify", "light.desk=on", "light.desk=off"}, {"verify", "person.guest=home"}} {
		if err := run(t.Context(), args, io.Discard); err == nil {
			t.Errorf("accepted %v", args)
		}
	}
	if calls.Load() != 2 {
		t.Error("unexpected request during validation")
	}
}
