package ha

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
)

func TestAccessDispatch(t *testing.T) {
	for _, tc := range []struct {
		a                            Access
		id, state, class, verb, path string
	}{
		{Garage, "cover.left", "closed", "garage", "open", "cover/open_cover"},
		{Garage, "cover.right", "open", "garage", "close", "cover/close_cover"},
		{Locks, "lock.front", "locked", "", "unlock", "lock/unlock"},
		{Locks, "lock.front", "unlocked", "", "lock", "lock/lock"},
		{Garage, "cover.left", "opening", "garage", "close", ""},
		{Garage, "cover.left", "open", "garage", "open", ""},
		{Garage, "cover.left", "closed", "shade", "open", ""},
		{Locks, "lock.front", "jammed", "", "unlock", ""},
		{Locks, "lock.front", "unavailable", "", "lock", ""},
	} {
		t.Run(tc.state+tc.verb+tc.class, func(t *testing.T) {
			var reads, writes atomic.Int32
			setup(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "GET" && r.URL.Path == "/prefix/api/states/"+tc.id {
					reads.Add(1)
					fmt.Fprintf(w, `{"entity_id":%q,"state":%q,"attributes":{"device_class":%q,"supported_features":3}}`, tc.id, tc.state, tc.class)
					return
				}
				writes.Add(1)
				if r.Method != "POST" || r.URL.Path != "/prefix/api/services/"+tc.path {
					t.Error("unexpected service call")
				}
				b, _ := io.ReadAll(r.Body)
				if string(b) != `{"entity_id":"`+tc.id+`"}` {
					t.Error("unexpected target")
				}
				fmt.Fprint(w, "[]")
			})
			run := func(args ...string) error { return tc.a.run(t.Context(), args, io.Discard) }
			if run(tc.verb, tc.id, "--confirm") == nil {
				t.Error("default write")
			}
			t.Setenv("HCTL_HA_ACCESS", tc.id)
			if run(tc.verb, tc.id) == nil || run(tc.verb, "all", "--confirm") == nil || reads.Load() != 0 {
				t.Error("invalid selection")
			}
			err := run(tc.verb, tc.id, "--confirm")
			if reads.Load() != 1 || tc.path == "" && (err == nil || writes.Load() != 0) || tc.path != "" && (err != nil || writes.Load() != 1) {
				t.Fatalf("reads %d writes %d err %v", reads.Load(), writes.Load(), err)
			}
		})
	}
}

func TestIncidentGroups(t *testing.T) {
	var states []State
	r := registry{}
	for _, id := range []string{"light.lamp", "sensor.a", "sensor.b", "sensor.c"} {
		states = append(states, State{Entity: Entity{ID: id}, State: "unavailable"})
		if strings.HasPrefix(id, "sensor.") {
			r[id] = location{"Office", "example", "setup_retry", ""}
		}
	}
	snap := (client{}).summarize(states, r)
	if len(snap.Devices) != 1 || len(snap.Incidents) != 2 || len(snap.Incidents[0].Affected) != 3 || snap.Incidents[0].EntryState != "setup_retry" {
		t.Fatal(snap)
	}
}

func TestSetupProblemOnlyReturnsCategories(t *testing.T) {
	for reason, want := range map[string]string{
		"Cannot connect to https://secret.invalid":         "connection",
		"Failed to decode JSON containing private payload": "invalid_json",
		"Authentication failed for private account":        "authentication",
		"Unknown problem with token=secret":                "",
	} {
		if got := setupProblem(reason); got != want {
			t.Errorf("problem = %q, want %q", got, want)
		}
	}
	t.Setenv("HCTL_HA_UI_URL", "https://user:secret@demo.invalid")
	if uiOrigin() != "" {
		t.Error("accepted URL with credentials")
	}
}

func TestHealthIncludesMissingAccessTargets(t *testing.T) {
	setup(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "[]")
	})
	t.Setenv("HCTL_HA_ACCESS", "lock.side,cover.bay")
	c, err := newClient()
	if err != nil {
		t.Fatal(err)
	}
	states, err := c.list(t.Context(), "lock", true)
	if err != nil || len(states) != 1 || states[0].ID != "lock.side" || states[0].State != "missing" {
		t.Fatalf("lock health = %+v, %v", states, err)
	}
}
