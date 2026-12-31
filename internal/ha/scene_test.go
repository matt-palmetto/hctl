package ha

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sync/atomic"
	"testing"
)

func TestSceneStrictBatch(t *testing.T) {
	var reads, writes atomic.Int32
	setup(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" && r.URL.Path == "/prefix/api/states" {
			reads.Add(1)
			fmt.Fprint(w, `[{"entity_id":"light.desk","state":"off","attributes":{"supported_color_modes":["xy"]}},{"entity_id":"switch.plug","state":"on"},{"entity_id":"light.other","state":"unavailable"}]`)
			return
		}
		writes.Add(1)
		if r.Method != "POST" || r.URL.Path != "/prefix/api/services/scene/apply" {
			t.Error("unexpected dispatch")
		}
		var req struct{ Entities map[string]targetState }
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Entities) != 2 || req.Entities["light.desk"] != (targetState{"on", 128}) || req.Entities["switch.plug"].State != "off" {
			t.Error("wrong states", req)
		}
		fmt.Fprint(w, "[]")
	})
	t.Setenv("HCTL_HA_CONTROL", "light.desk,light.other,switch.plug,script.movie")
	apply := func(args ...string) error { return run(t.Context(), append([]string{"apply"}, args...), io.Discard) }
	for _, args := range [][]string{{}, {"light.desk=0%"}, {"light.desk=101%"}, {"light.desk=50"}, {"light.desk=off", "light.desk=on"}, {"switch.plug=20%"}, {"script.movie=on"}, {"lock.front=on"}, {"light.unknown=on"}} {
		if apply(args...) == nil {
			t.Errorf("accepted %v", args)
		}
	}
	if reads.Load() != 0 || writes.Load() != 0 {
		t.Error("invalid scene reached HA")
	}
	if apply("light.desk=on", "light.other=on") == nil || writes.Load() != 0 {
		t.Error("partial scene dispatched")
	}
	if err := apply("light.desk=50%", "switch.plug=off"); err != nil {
		t.Fatal(err)
	}
	if reads.Load() != 2 || writes.Load() != 1 {
		t.Errorf("reads %d, writes %d", reads.Load(), writes.Load())
	}
}

func TestSceneRequiresEveryTarget(t *testing.T) {
	setup(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Error("sent an incomplete scene")
		}
		// A repeated row must never count as a different, missing light.
		fmt.Fprint(w, `[{"entity_id":"light.desk","state":"on"},{"entity_id":"light.desk","state":"on"}]`)
	})
	t.Setenv("HCTL_HA_CONTROL", "light.desk,light.hall")
	if err := run(t.Context(), []string{"apply", "light.desk=off", "light.hall=on"}, io.Discard); err == nil {
		t.Fatal("accepted a scene with a missing target")
	}
}
