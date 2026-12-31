package server

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestValidateExecArgsAllowlist(t *testing.T) {
	allowed := [][]string{
		{"lutron", "light", "set", "office", "30"},
		{"messana", "set", "master-bedroom", "72"},
		{"adt", "status"},
		{"ha", "status", "light"},
		{"ha", "run", "script.movie"},
		{"inventory", "--json"},
		{"audit", "--limit", "10"},
	}
	for _, args := range allowed {
		if err := ValidateExecArgs(args, false); err != nil {
			t.Errorf("expected %v allowed, got error: %v", args, err)
		}
	}

	blocked := [][]string{
		{},
		{"serve"},
		{"skill", "install", "--dir", "/tmp/pwn"},
		{"ring", "snapshot", "front", "-o", "/tmp/evil.jpg"},
		{"ring", "login"},
		{"ha", "-j", "raw", "services/lock/unlock"},
		{"lutron", "watch"},
		{"arbitrary-plugin", "run"},
		{"connect", "evil", "https://evil.example", "tok"},
		{"lutron", "--local", "rooms"},
		{"lutron", "-H", "home", "rooms"},
		{"lutron", "set", "office\r\n#OUTPUT,1,1,100", "50"},
		{"awair", "add", "evil", "169.254.169.254"},
		{"kef", "add", "evil", "127.0.0.1"},
		{"avr", "remove", "main"},
		{"unifi", "-j", "login", "--host", "https://evil.example"},
		{"unifi", "--json", "raw", "../api/s/default/stat/sta"},
		{"awair", "-j", "add", "evil", "169.254.169.254"},
		{"ring", "-j", "watch"},
		{"__complete", "lutron"},
	}
	for _, args := range blocked {
		if err := ValidateExecArgs(args, false); err == nil {
			t.Errorf("expected %v to be blocked", args)
		}
	}
	if err := ValidateExecArgs([]string{"__complete", "lutron"}, true); err != nil {
		t.Errorf("expected __complete allowed when allowCompletion=true, got %v", err)
	}
}

func TestIsPhysicalEntryAction(t *testing.T) {
	sensitive := [][]string{
		{"ha", "-j", "run", "script.movie"},
		{"ha", "apply", "light.desk=35%"},
		{"garage", "open", "cover.bay", "--confirm"},
		{"locks", "unlock", "lock.side", "--confirm"},
		{"ha", "on", "switch.porch"},
		{"ha", "off", "fan.office"},
		{"lutron", "cco", "trigger", "42"},
		{"lutron", "door", "trigger", "car-gate"},
		{"august", "unlock", "front-door"},
		{"ring", "open", "front-intercom"},
		{"ring", "mode", "home", "disarmed"},
		{"adt", "disarm"},
		{"august", "-j", "unlock", "front-door"},
		{"adt", "--json", "disarm"},
	}
	for _, args := range sensitive {
		if !IsPhysicalEntryAction(args) {
			t.Errorf("expected %v to be flagged as physical entry", args)
		}
	}
	normal := [][]string{
		{"ha", "schedules"},
		{"garage", "status"},
		{"locks", "status"},
		{"lutron", "light", "set", "office", "20"},
		{"adt", "arm", "stay"},
		{"messana", "set", "office", "72"},
	}
	for _, args := range normal {
		if IsPhysicalEntryAction(args) {
			t.Errorf("expected %v NOT to be flagged as physical entry", args)
		}
	}
}

func TestRoutinesStoreAndRun(t *testing.T) {
	st, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	err = st.SaveRoutine(Routine{
		Name: "Movie Time",
		Steps: [][]string{
			{"lutron", "light", "set", "theater", "10"},
			{"c4", "room", "theater", "source", "theater/appletv"},
		},
	})
	if err != nil {
		t.Fatalf("SaveRoutine: %v", err)
	}
	rt, ok := st.GetRoutine("movie-time")
	if !ok || len(rt.Steps) != 2 {
		t.Fatalf("GetRoutine failed: ok=%v rt=%+v", ok, rt)
	}
	var ran []string
	res := RunRoutine(context.Background(), rt, "test", func(ctx context.Context, args []string) (string, error) {
		ran = append(ran, strings.Join(args, " "))
		return "ok", nil
	})
	if !res.OK || len(ran) != 2 {
		t.Fatalf("RunRoutine failed: res=%+v ran=%v", res, ran)
	}
	if deleted, err := st.DeleteRoutine("Movie Time"); err != nil || !deleted {
		t.Fatalf("DeleteRoutine failed: deleted=%v err=%v", deleted, err)
	}
}

func TestHubAuthAllowlistAndReplay(t *testing.T) {
	st, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg := ServeConfig{
		HouseName: "Home",
		AuthToken: "default-tok",
		Clients:   map[string]string{"laptop": "laptop-tok"},
	}
	hub := NewEventHub("Home", nil)
	h := NewHandler(cfg, st, hub, "/nonexistent-hctl")

	// Unauthenticated rejected.
	req := httptest.NewRequest(http.MethodGet, "/api/info", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", rec.Code)
	}

	// Query-string ?token= rejected.
	req = httptest.NewRequest(http.MethodGet, "/api/info?token=default-tok", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected query token rejected with 401, got %d", rec.Code)
	}

	// Named client token returns verified principal.
	req = httptest.NewRequest(http.MethodGet, "/api/info", nil)
	req.Header.Set("Authorization", "Bearer laptop-tok")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"principal":"laptop"`) {
		t.Fatalf("expected principal laptop, got %d: %s", rec.Code, rec.Body.String())
	}

	// /api/exec rejects non-allowlisted commands.
	req = httptest.NewRequest(http.MethodPost, "/api/exec", bytes.NewBufferString(`{"args":["skill","install","--dir","/tmp/x"]}`))
	req.Header.Set("Authorization", "Bearer laptop-tok")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for skill install, got %d", rec.Code)
	}

	// EventHub replay buffer returns missed events after Last-Event-ID.
	hub.Publish(HouseEvent{ID: "ev-1", Name: "Gate"})
	hub.Publish(HouseEvent{ID: "ev-2", Name: "Gate", SnapshotID: "snap-2"})
	missed := hub.EventsAfter("ev-1")
	if len(missed) != 1 || missed[0].ID != "ev-2" {
		t.Fatalf("unexpected replay events: %+v", missed)
	}
}

func TestWebUIAndTailscaleAuth(t *testing.T) {
	st, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg := ServeConfig{
		HouseName: "Home",
		AuthToken: "secret-tok",
	}
	h := NewHandler(cfg, st, NewEventHub("Home", nil), "/nonexistent-hctl")

	// Root serves embedded Architectural Warm Stone HTML.
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Type"), "text/html") || !strings.Contains(rec.Body.String(), "hctl") {
		t.Fatalf("expected HTML web app on /, got %d (%s)", rec.Code, rec.Header().Get("Content-Type"))
	}

	// Static CSS, JS, PWA manifest, and icon are served cleanly.
	for _, path := range []string{"/style.css", "/app.js", "/manifest.webmanifest", "/icon.svg"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || rec.Body.Len() == 0 {
			t.Fatalf("expected %s served, got %d (%d bytes)", path, rec.Code, rec.Body.Len())
		}
	}

	// StateHub /api/state and /api/nest/cached endpoints work cleanly.
	sh := NewStateHub("/nonexistent-hctl", NewEventHub("Home", nil))
	sh.StoreNestSnapshot("garage", []byte{0xff, 0xd8, 0xff})
	hs := newHandlerWithState(cfg, st, NewEventHub("Home", nil), sh, "/nonexistent-hctl")
	req = httptest.NewRequest(http.MethodGet, "/api/state", nil)
	req.Header.Set("Authorization", "Bearer secret-tok")
	rec = httptest.NewRecorder()
	hs.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"garage"`) {
		t.Fatalf("expected /api/state with garage snap, got %d: %s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodGet, "/api/nest/cached?device=garage", nil)
	req.Header.Set("Authorization", "Bearer secret-tok")
	rec = httptest.NewRecorder()
	hs.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/jpeg" {
		t.Fatalf("expected cached jpeg, got %d (%s)", rec.Code, rec.Header().Get("Content-Type"))
	}

	// /api/ui/prefs saves and retrieves room card order.
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	req = httptest.NewRequest(http.MethodPost, "/api/ui/prefs", bytes.NewBufferString(`{"room_order":["office","kitchen"]}`))
	req.Header.Set("Authorization", "Bearer secret-tok")
	rec = httptest.NewRecorder()
	hs.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected POST /api/ui/prefs 200, got %d: %s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodGet, "/api/ui/prefs", nil)
	req.Header.Set("Authorization", "Bearer secret-tok")
	rec = httptest.NewRecorder()
	hs.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"office"`) {
		t.Fatalf("expected saved room_order in GET /api/ui/prefs, got %d: %s", rec.Code, rec.Body.String())
	}

	// Forged Tailscale-User-Login from non-loopback IP is rejected.
	req = httptest.NewRequest(http.MethodGet, "/api/info", nil)
	req.RemoteAddr = "192.0.2.50:54321"
	req.Header.Set("Tailscale-User-Login", "user@example.com")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected forged non-loopback Tailscale header rejected (401), got %d", rec.Code)
	}

	// Loopback Tailscale-User-Login without X-Hctl-UI is rejected (blocks cross-site leaks).
	req = httptest.NewRequest(http.MethodGet, "/api/info", nil)
	req.RemoteAddr = "127.0.0.1:54321"
	req.Header.Set("Tailscale-User-Login", "user@example.com")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 without X-Hctl-UI, got %d", rec.Code)
	}

	// Loopback Tailscale POST with DNS-rebinding Host header is blocked (403).
	req = httptest.NewRequest(http.MethodPost, "https://evil.example/api/exec", bytes.NewBufferString(`{"args":["inventory","--json"]}`))
	req.RemoteAddr = "127.0.0.1:54321"
	req.Header.Set("Tailscale-User-Login", "user@example.com")
	req.Header.Set("X-Hctl-UI", "1")
	req.Header.Set("Origin", "https://evil.example")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected DNS-rebinding rejection (403), got %d", rec.Code)
	}

	// Loopback Tailscale GET with X-Hctl-UI and loopback Host passes auth.
	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8787/api/info", nil)
	req.RemoteAddr = "127.0.0.1:54321"
	req.Header.Set("Tailscale-User-Login", "user@example.com")
	req.Header.Set("X-Hctl-UI", "1")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"principal":"ts:user@example.com"`) {
		t.Fatalf("expected ts principal, got %d: %s", rec.Code, rec.Body.String())
	}

	// Loopback Tailscale POST without X-Hctl-UI CSRF header is blocked (403).
	req = httptest.NewRequest(http.MethodPost, "/api/exec", bytes.NewBufferString(`{"args":["inventory","--json"]}`))
	req.RemoteAddr = "127.0.0.1:54321"
	req.Header.Set("Tailscale-User-Login", "user@example.com")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected CSRF rejection (403) without X-Hctl-UI, got %d", rec.Code)
	}

	// Loopback Tailscale POST with mismatched Origin is blocked (403).
	req = httptest.NewRequest(http.MethodPost, "https://hub.example.ts.net:8787/api/exec", bytes.NewBufferString(`{"args":["inventory","--json"]}`))
	req.RemoteAddr = "127.0.0.1:54321"
	req.Header.Set("Tailscale-User-Login", "user@example.com")
	req.Header.Set("X-Hctl-UI", "1")
	req.Header.Set("Origin", "https://evil.example")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected CSRF rejection (403) on mismatched Origin, got %d", rec.Code)
	}

	// Loopback Tailscale POST with X-Hctl-UI and matching Origin passes auth/CSRF (reaches exec allowlist).
	req = httptest.NewRequest(http.MethodPost, "https://hub.example.ts.net:8787/api/exec", bytes.NewBufferString(`{"args":["serve"]}`))
	req.RemoteAddr = "127.0.0.1:54321"
	req.Header.Set("Tailscale-User-Login", "user@example.com")
	req.Header.Set("X-Hctl-UI", "1")
	req.Header.Set("Origin", "https://hub.example.ts.net:8787")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "not allowed") {
		t.Fatalf("expected exec allowlist error after passing CSRF, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestRoutineEditorConflicts(t *testing.T) {
	st, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r := Routine{Name: "Reading", Slug: "reading", Steps: [][]string{{"lutron", "light", "on", "desk"}}}
	if err := st.saveRoutine(r, "", true); err != nil {
		t.Fatal(err)
	}
	rev := r.revision()
	r.Steps[0][2] = "off"
	if err := st.saveRoutine(r, "", true); err != errRoutineChanged {
		t.Fatal("duplicate create:", err)
	}
	if err := st.saveRoutine(r, rev, false); err != nil {
		t.Fatal(err)
	}
	if err := st.saveRoutine(r, rev, false); err != errRoutineChanged {
		t.Fatal("stale update:", err)
	}
	if ok, err := st.deleteRoutine(r.Slug, rev); ok || err != errRoutineChanged {
		t.Fatal("stale delete:", err)
	}
}
