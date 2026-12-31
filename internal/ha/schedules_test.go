package ha

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
)

func TestReadOnlyAgenda(t *testing.T) {
	var count atomic.Int32
	setup(t, func(w http.ResponseWriter, r *http.Request) {
		count.Add(1)
		if r.Method != "GET" {
			t.Error("agenda attempted a write")
		}
		switch strings.TrimPrefix(r.URL.Path, "/prefix/api/") {
		case "config":
			fmt.Fprint(w, `{"time_zone":"Europe/Paris","latitude":22.32}`)
		case "states":
			fmt.Fprint(w, `[
 {"entity_id":"automation.day","state":"on","attributes":{"id":"123","friendly_name":"Day"}},
 {"entity_id":"automation.night","state":"off","attributes":{"id":"456","friendly_name":"Night"}},
 {"entity_id":"automation.yaml","state":"on","attributes":{"id":"../private","friendly_name":"YAML"}},
 {"entity_id":"sun.sun","attributes":{"next_setting":"2026-03-01T17:00:00+00:00"}}]`)
		case "config/automation/config/123":
			fmt.Fprint(w, `{"triggers":[{"trigger":"time","at":["06:00","07:15:00"],"weekday":["mon","fri"]}],"actions":[{"if":[{"condition":"template","value_template":"private"}],"then":[{"repeat":{"sequence":[{"action":"lock.lock","target":{"entity_id":"lock.side"},"data":{"code":"private"}}]}}]},{"action":"notify.send_message","data":{"message":"private","action":"lock.unlock"}}]}`)
		case "config/automation/config/456":
			fmt.Fprint(w, `{"trigger":{"platform":"sun","event":"sunset","offset":"-00:20:00"},"action":{"service":"light.turn_on","entity_id":"light.desk"}}`)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
		}
	})
	t.Setenv("HCTL_HA_UI_URL", "https://demo.invalid")
	var cache AgendaCache
	a, err := cache.Read(t.Context(), false)
	if err != nil || len(a.Items) != 3 || a.Zone != "Europe/Paris" {
		t.Fatalf("agenda: %+v %v", a, err)
	}
	day, night := a.Items[0], a.Items[1]
	if !day.Conditional || !day.Enabled || len(day.Triggers) != 2 || day.Triggers[0].At != "06:00:00" || len(day.Triggers[0].Days) != 2 || len(day.Actions) != 1 || day.Actions[0] != "lock.lock lock.side" {
		t.Fatal(day)
	}
	if night.Enabled || len(night.Triggers) != 1 || night.Triggers[0].Next != "2026-03-01T16:40:00Z" {
		t.Fatal(night)
	}
	if len(a.Items[2].Triggers) != 0 || a.Items[2].Link != "" {
		t.Fatal("linked an unmanaged definition")
	}
	b, _ := json.Marshal(a)
	if strings.Contains(string(b), "private") || strings.Contains(string(b), "latitude") {
		t.Error("leaked private definition")
	}
	if _, err := cache.Read(t.Context(), false); err != nil || count.Load() != 4 {
		t.Fatal("cache miss")
	}
}

func TestAgendaDoesNotGuessDynamicTimes(t *testing.T) {
	triggers := readTriggers([]any{
		map[string]any{"trigger": "time", "at": []any{"7:05", "input_datetime.wakeup"}},
		map[string]any{"platform": "time", "at": "18:30", "weekday": "{{ days }}"},
		map[string]any{"trigger": "time", "at": "19:00", "enabled": false},
		map[string]any{"trigger": "sun", "event": "sunset", "offset": "--00:30:00"},
	}, nil)
	if len(triggers) != 4 || triggers[0].At != "07:05:00" {
		t.Fatalf("unexpected triggers: %+v", triggers)
	}
	for _, tr := range triggers[1:] {
		if tr.Kind != "dynamic" || tr.At != "" || tr.Next != "" {
			t.Errorf("predicted a dynamic trigger: %+v", tr)
		}
	}
}
