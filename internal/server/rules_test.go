package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSolarTimes(t *testing.T) {
	loc := time.FixedZone("EST", -5*3600)
	day := time.Date(2026, 12, 30, 12, 0, 0, 0, loc)
	sr, ss, ok := SolarTimes(day, 40.7128, -74.0060)
	if !ok {
		t.Fatal("expected valid solar times")
	}
	if sr.Hour() != 7 && sr.Hour() != 8 {
		t.Fatalf("unexpected winter sunrise hour: %v", sr)
	}
	if ss.Hour() != 16 && ss.Hour() != 17 {
		t.Fatalf("unexpected winter sunset hour: %v", ss)
	}
	if !ss.After(sr) {
		t.Fatalf("sunset %v should be after sunrise %v", ss, sr)
	}
}

func TestTimelineRecordAndImage(t *testing.T) {
	dir := t.TempDir()
	tl, err := NewTimeline(dir)
	if err != nil {
		t.Fatal(err)
	}
	ev := HouseEvent{
		ID:      "nest-evt-1",
		Source:  "nest",
		Kind:    "person",
		Device:  "driveway",
		Name:    "Driveway",
		Message: "Person spotted at Driveway",
	}
	tl.Record(ev, nil)
	list := tl.List(10)
	if len(list) != 1 || list[0].HasImage {
		t.Fatalf("expected 1 entry without image, got %+v", list)
	}
	// Update same ID with image bytes.
	tl.Record(ev, []byte{0xff, 0xd8, 0xff, 0xd9})
	list = tl.List(10)
	if len(list) != 1 || !list[0].HasImage {
		t.Fatalf("expected 1 entry with image, got %+v", list)
	}
	img, ok := tl.ReadImage(ev.ID)
	if !ok || len(img) != 4 {
		t.Fatalf("ReadImage failed: ok=%v len=%d", ok, len(img))
	}
}

func TestRuleEngineEventTrigger(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveRoutine(Routine{
		Name:  "Cinema",
		Steps: [][]string{{"lutron", "light", "off", "cinema"}},
	}); err != nil {
		t.Fatal(err)
	}

	events := NewEventHub("Home", nil)
	var mu sync.Mutex
	var executed [][]string
	execFn := func(ctx context.Context, args []string, src string) (string, error) {
		mu.Lock()
		executed = append(executed, args)
		mu.Unlock()
		return "ok", nil
	}

	re, err := NewRuleEngine(dir, store, events, nil, 40.7128, -74.0060, execFn)
	if err != nil {
		t.Fatal(err)
	}
	if err := re.Save(Rule{
		Name:    "Cinema Keypad",
		Enabled: true,
		Trigger: "event",
		Source:  "lutron",
		Kind:    "button",
		Device:  "cinema",
		Value:   "2",
		Routine: "cinema",
	}); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	re.Start(ctx)
	time.Sleep(30 * time.Millisecond)

	// Non-matching button should not fire.
	events.Publish(HouseEvent{ID: "b1", Source: "lutron", Kind: "button", Device: "cinema/entry", Value: "1"})
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	if len(executed) != 0 {
		mu.Unlock()
		t.Fatalf("expected 0 executions for non-matching button, got %v", executed)
	}
	mu.Unlock()

	// Matching button fires the routine.
	events.Publish(HouseEvent{ID: "b2", Source: "lutron", Kind: "button", Device: "cinema/entry", Value: "2"})
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(executed)
		mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(executed) != 1 || strings.Join(executed[0], " ") != "lutron light off cinema" {
		t.Fatalf("expected routine execution, got %v", executed)
	}
}

func TestRulesAndTimelineHTTP(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	tl, err := NewTimeline(dir + "/tl")
	if err != nil {
		t.Fatal(err)
	}
	tl.Record(HouseEvent{ID: "ev-1", Source: "ring", Kind: "ding", Device: "gate", Message: "Doorbell"}, []byte("jpeg"))
	events := NewEventHub("Home", nil)
	re, err := NewRuleEngine(dir, store, events, nil, 40.7128, -74.0060, nil)
	if err != nil {
		t.Fatal(err)
	}
	cfg := ServeConfig{HouseName: "Home", AuthToken: "secret"}
	h := newHandlerFull(cfg, store, events, nil, tl, re, "hctl")

	// Timeline list
	req := httptest.NewRequest(http.MethodGet, "/api/timeline", nil)
	req.Header.Set("Authorization", "Bearer secret")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "ev-1") {
		t.Fatalf("timeline failed: %d %s", w.Code, w.Body.String())
	}

	// Timeline image
	req = httptest.NewRequest(http.MethodGet, "/api/timeline/image/ev-1", nil)
	req.Header.Set("Authorization", "Bearer secret")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK || w.Body.String() != "jpeg" {
		t.Fatalf("timeline image failed: %d %s", w.Code, w.Body.String())
	}

	// Save & toggle rule
	req = httptest.NewRequest(http.MethodPost, "/api/rules", strings.NewReader(`{"name":"Sunset","enabled":true,"trigger":"sun","sun_event":"sunset","offset_min":-10,"steps":[["lutron","light","set","driveway","40"]]}`))
	req.Header.Set("Authorization", "Bearer secret")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("save rule failed: %d %s", w.Code, w.Body.String())
	}

	req = httptest.NewRequest(http.MethodPost, "/api/rules", strings.NewReader(`{"name":"Sunset","trigger":"schedule","time":"18:25","alert_title":"New"}`))
	req.Header.Set("Authorization", "Bearer secret")
	req.Header.Set("If-None-Match", "*")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusPreconditionFailed || re.List()[0].Trigger != "sun" {
		t.Fatalf("would overwrite an existing rule: %d %s", w.Code, w.Body.String())
	}

	req = httptest.NewRequest(http.MethodPost, "/api/rules/toggle", strings.NewReader(`{"name":"sunset","enabled":false}`))
	req.Header.Set("Authorization", "Bearer secret")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"enabled":false`) {
		t.Fatalf("toggle rule failed: %d %s", w.Code, w.Body.String())
	}
}

func TestScheduledSceneChecksTargetsBeforeSaving(t *testing.T) {
	t.Setenv("HCTL_HA_URL", "https://ha.invalid")
	t.Setenv("HCTL_HA_TOKEN", "test-token")
	t.Setenv("HCTL_HA_CONTROL", "light.desk")
	t.Setenv("HCTL_HA_ACCESS", "")
	engine, err := NewRuleEngine(t.TempDir(), nil, nil, nil, 0, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	rule := Rule{
		Name:    "Evening",
		Trigger: "schedule",
		Time:    "18:00",
		Steps:   [][]string{{"ha", "apply", "light.desk=35%"}},
	}
	if err := engine.Save(rule); err != nil {
		t.Fatal(err)
	}

	// Changing the allowlist invalidates the saved step at execution time too.
	t.Setenv("HCTL_HA_CONTROL", "light.hall")
	if err := engine.Save(rule); err == nil {
		t.Fatal("saved a scene with a revoked target")
	}
	res := RunRoutine(t.Context(), Routine{Steps: rule.Steps}, "test", func(context.Context, []string) (string, error) {
		t.Fatal("dispatched a scene with a revoked target")
		return "", nil
	})
	if res.OK {
		t.Fatal("reported a rejected scene as successful")
	}
}
