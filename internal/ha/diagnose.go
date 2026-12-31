package ha

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dhh/hctl/internal/config"
	"github.com/dhh/hctl/internal/output"
	"golang.org/x/net/websocket"
)

type location struct{ Area, Platform, Entry, Problem string }

// Config entry errors can contain private URLs, user names and credentials.
// Only return stable categories, even when the original message is unfamiliar.
func setupProblem(reason string) string {
	reason = strings.ToLower(reason)
	switch {
	case strings.Contains(reason, "decode json"), strings.Contains(reason, "invalid json"):
		return "invalid_json"
	case strings.Contains(reason, "communicating with"), strings.Contains(reason, "cannot connect"), strings.Contains(reason, "connection refused"), strings.Contains(reason, "timed out"):
		return "connection"
	case strings.Contains(reason, "authentication failed"), strings.Contains(reason, "invalid credentials"):
		return "authentication"
	}
	return ""
}

type registry map[string]location

// Join only public labels and integration states. Never send registry records,
// identifiers, connection details or configuration entries to the browser.
func (c client) registry(ctx context.Context) (registry, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cfg, err := websocket.NewConfig("ws"+strings.TrimPrefix(c.base, "http")+"/api/websocket", c.base)
	if err != nil {
		return nil, err
	}
	ws, err := cfg.DialContext(ctx)
	if err != nil {
		return nil, err
	}
	defer ws.Close()
	deadline, _ := ctx.Deadline()
	if err := ws.SetDeadline(deadline); err != nil {
		return nil, err
	}
	ws.MaxPayloadBytes = 32 << 20
	var hello struct{ Type string }
	if err := websocket.JSON.Receive(ws, &hello); err != nil || hello.Type != "auth_required" {
		return nil, errors.New("unexpected HA handshake")
	}
	if err := websocket.JSON.Send(ws, map[string]string{"type": "auth", "access_token": c.token}); err != nil {
		return nil, err
	}
	if err := websocket.JSON.Receive(ws, &hello); err != nil || hello.Type != "auth_ok" {
		return nil, errors.New("registry authentication failed")
	}
	var entities []struct {
		ID       string `json:"entity_id"`
		Area     string `json:"area_id"`
		Device   string `json:"device_id"`
		Entry    string `json:"config_entry_id"`
		Platform string `json:"platform"`
	}
	var devices []struct {
		ID   string
		Area string `json:"area_id"`
	}
	var areas []struct {
		ID   string `json:"area_id"`
		Name string
	}
	var entries []struct {
		ID     string `json:"entry_id"`
		State  string
		Reason string
	}
	requests := []struct {
		command string
		dst     any
	}{
		{"config/entity_registry/list", &entities}, {"config/device_registry/list", &devices}, {"config/area_registry/list", &areas}, {"config_entries/get", &entries},
	}
	for i, q := range requests {
		if err := websocket.JSON.Send(ws, map[string]any{"id": i + 1, "type": q.command}); err != nil {
			return nil, err
		}
		reply := struct {
			ID      int
			Success bool
			Result  any
		}{Result: q.dst}
		if err := websocket.JSON.Receive(ws, &reply); err != nil {
			return nil, err
		}
		if reply.ID != i+1 || !reply.Success {
			return nil, fmt.Errorf("cannot read %s", q.command)
		}
	}
	deviceArea, areaName, entryState := map[string]string{}, map[string]string{}, map[string]string{}
	for _, d := range devices {
		deviceArea[d.ID] = d.Area
	}
	for _, a := range areas {
		areaName[a.ID] = a.Name
	}
	problems := map[string]string{}
	for _, e := range entries {
		entryState[e.ID] = e.State
		if e.State == "setup_retry" || e.State == "setup_error" {
			problems[e.ID] = setupProblem(e.Reason)
		}
	}
	out := registry{}
	for _, e := range entities {
		area := e.Area
		if area == "" {
			area = deviceArea[e.Device]
		}
		out[e.ID] = location{areaName[area], e.Platform, entryState[e.Entry], problems[e.Entry]}
	}
	return out, nil
}

type Device struct {
	State
	Area     string `json:"area,omitempty"`
	Platform string `json:"platform,omitempty"`
}
type Incident struct {
	Integration string  `json:"integration"`
	EntryState  string  `json:"entry_state,omitempty"`
	Problem     string  `json:"problem,omitempty"`
	Link        string  `json:"link,omitempty"`
	Affected    []State `json:"affected"`
}
type Snapshot struct {
	At            time.Time  `json:"at"`
	Devices       []Device   `json:"devices"`
	Incidents     []Incident `json:"incidents"`
	RegistryStale bool       `json:"registry_stale,omitempty"`
}

func (c client) summarize(states []State, r registry) Snapshot {
	out := Snapshot{At: time.Now().UTC(), Devices: []Device{}, Incidents: []Incident{}}
	origin := uiOrigin()
	type key struct{ platform, entry, problem string }
	groups := map[key]int{}
	for _, s := range states {
		loc := r[s.ID]
		if loc.Platform == "" {
			loc.Platform = "unassigned"
		}
		if s.State == "unknown" || s.State == "unavailable" || s.State == "missing" {
			k := key{loc.Platform, loc.Entry, loc.Problem}
			idx, ok := groups[k]
			if !ok {
				idx = len(out.Incidents)
				groups[k] = idx
				group := Incident{Integration: k.platform, EntryState: k.entry, Problem: k.problem}
				if origin != "" && simpleWord.MatchString(k.platform) && k.platform != "unassigned" {
					group.Link = origin + "/config/integrations/integration/" + k.platform
				}
				out.Incidents = append(out.Incidents, group)
			}
			out.Incidents[idx].Affected = append(out.Incidents[idx].Affected, s)
		}
		switch domain(s.ID) {
		case "light", "fan", "script", "scene", "lock", "media_player":
		case "cover":
			if !Garage.accepts(s) {
				continue
			}
		case "switch":
			if !c.control[s.ID] {
				continue
			}
		default:
			continue
		}
		if c.control[s.ID] {
			s.Actions = actions(domain(s.ID))
		}
		if c.access[s.ID] {
			s.Actions = accessActions(s)
		}
		out.Devices = append(out.Devices, Device{s, loc.Area, loc.Platform})
	}
	slices.SortStableFunc(out.Incidents, func(a, b Incident) int { return len(b.Affected) - len(a.Affected) })
	return out
}

// Monitor coalesces requests across tabs. The hub does no HA polling while idle.
type Monitor struct {
	mu                      sync.Mutex
	client                  client
	registry                registry
	nextRegistry, nextToken time.Time
	cached                  Snapshot
	stale                   bool
}

func (m *Monitor) Read(ctx context.Context) (Snapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if time.Since(m.cached.At) < 2*time.Second {
		return m.cached, nil
	}
	if time.Now().After(m.nextToken) {
		c, err := newClient()
		if err != nil {
			return Snapshot{}, err
		}
		c.token, err = config.ResolveSecret(c.token)
		if err != nil || c.token == "" {
			return Snapshot{}, errors.New("cannot resolve HCTL_HA_TOKEN")
		}
		m.client = c
		m.nextToken = time.Now().Add(30 * time.Minute)
	}
	c := m.client
	if time.Now().After(m.nextRegistry) {
		r, err := c.registry(ctx)
		m.stale = err != nil
		m.nextRegistry = time.Now().Add(time.Minute)
		if err == nil {
			m.registry = r
			m.nextRegistry = time.Now().Add(5 * time.Minute)
		}
	}
	states, err := c.list(ctx, "", false)
	if err != nil {
		m.nextToken = time.Time{}
		return Snapshot{}, err
	}
	missing := map[string]bool{}
	for id := range c.control {
		missing[id] = true
	}
	for id := range c.access {
		missing[id] = true
	}
	for _, s := range states {
		delete(missing, s.ID)
	}
	for id := range missing {
		states = append(states, State{Entity: Entity{ID: id}, State: "missing"})
	}
	m.cached = c.summarize(states, m.registry)
	m.cached.RegistryStale = m.stale
	return m.cached, nil
}

func diagnose(ctx context.Context, out io.Writer, j bool) error {
	var monitor Monitor
	snap, err := monitor.Read(ctx)
	if err != nil {
		return err
	}
	if snap.RegistryStale {
		return errors.New("Home Assistant registry unavailable; check permissions or use ha health")
	}
	if j {
		return output.PrintJSON(out, snap.Incidents)
	}
	var rows [][]string
	for _, i := range snap.Incidents {
		rows = append(rows, []string{i.Integration, i.EntryState, fmt.Sprint(len(i.Affected)), i.Affected[0].ID})
	}
	output.Table(out, []string{"INTEGRATION", "ENTRY", "AFFECTED", "EXAMPLE"}, rows)
	return nil
}
