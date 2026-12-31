package ha

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dhh/hctl/internal/config"
	"github.com/dhh/hctl/internal/output"
)

// Agenda is a read-only projection. Home Assistant remains the scheduler.
// Never return raw automation definitions, notification bodies or templates.
type Agenda struct {
	At    time.Time    `json:"at"`
	Zone  string       `json:"zone"`
	Items []Automation `json:"items"`
}

type Automation struct {
	Entity
	Enabled     bool      `json:"enabled"`
	Last        string    `json:"last,omitempty"`
	Triggers    []Trigger `json:"triggers,omitempty"`
	Actions     []string  `json:"actions,omitempty"`
	Conditional bool      `json:"conditional,omitempty"`
	Link        string    `json:"link,omitempty"`
	configID    string
}

type Trigger struct {
	Kind   string   `json:"kind"`
	At     string   `json:"at,omitempty"`
	Days   []string `json:"days,omitempty"`
	Offset int      `json:"offset,omitempty"`
	Next   string   `json:"next,omitempty"`
}

func getJSON(ctx context.Context, c client, path string, dst any) error {
	body, err := c.request(ctx, path, nil)
	if err != nil {
		return err
	}
	defer body.Close()
	return json.NewDecoder(io.LimitReader(body, 4<<20)).Decode(dst)
}

func uiOrigin() string {
	u, err := url.Parse(os.Getenv("HCTL_HA_UI_URL"))
	if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") ||
		(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

var configKey = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)
var simpleWord = regexp.MustCompile(`^[a-z_]+$`)

func values(v any) []any {
	switch x := v.(type) {
	case nil:
		return nil
	case []any:
		return x
	default:
		return []any{x}
	}
}

func textField(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := m[k].(string); ok && s != "" {
			return s
		}
	}
	return ""
}

func sunOffset(raw any) (int, bool) {
	if raw == nil {
		return 0, true
	}
	if n, ok := raw.(float64); ok && n >= -86400 && n <= 86400 {
		return int(n), true
	}
	v, ok := raw.(string)
	if !ok {
		return 0, false
	}
	clock := v
	if strings.HasPrefix(v, "-") || strings.HasPrefix(v, "+") {
		clock = v[1:]
	}
	t, err := time.Parse("15:04:05", clock)
	if err != nil {
		return 0, false
	}
	seconds := t.Hour()*3600 + t.Minute()*60 + t.Second()
	if strings.HasPrefix(v, "-") {
		seconds = -seconds
	}
	return seconds, true
}

func readTriggers(raw any, sun map[string]string) []Trigger {
	var out []Trigger
	for _, item := range values(raw) {
		m, _ := item.(map[string]any)
		if m["enabled"] == false {
			continue
		}
		kind := textField(m, "trigger", "platform")
		if !simpleWord.MatchString(kind) {
			kind = "other"
		}
		if kind == "time" {
			var days []string
			for _, v := range values(m["weekday"]) {
				d, _ := v.(string)
				if !slices.Contains([]string{"mon", "tue", "wed", "thu", "fri", "sat", "sun"}, d) {
					days = nil
					kind = "dynamic"
					break
				}
				days = append(days, d)
			}
			if times := values(m["at"]); kind == "time" && len(times) > 0 {
				for _, v := range times {
					at, _ := v.(string)
					layout := "15:04:05"
					if strings.Count(at, ":") == 1 {
						layout = "15:04"
					}
					t, err := time.Parse(layout, at)
					if err != nil {
						out = append(out, Trigger{Kind: "dynamic"})
						continue
					}
					out = append(out, Trigger{Kind: "time", At: t.Format("15:04:05"), Days: days})
				}
				continue
			}
			kind = "dynamic"
		}
		if kind == "sun" {
			event := textField(m, "event")
			offset, ok := sunOffset(m["offset"])
			if ok && (event == "sunset" || event == "sunrise") {
				tr := Trigger{Kind: event, Offset: offset}
				if next, err := time.Parse(time.RFC3339, sun[event]); err == nil {
					tr.Next = next.Add(time.Duration(offset) * time.Second).Format(time.RFC3339)
				}
				out = append(out, tr)
				continue
			}
			kind = "dynamic"
		}
		if kind == "zone" && (m["event"] == "enter" || m["event"] == "leave") {
			kind = "zone_" + textField(m, "event")
		}
		out = append(out, Trigger{Kind: kind})
	}
	return out
}

// Visit only control-flow branches. A nested "action" inside a webhook or
// notification payload is data, and must not be interpreted as a service call.
func (a *Automation) collect(raw any, depth int) {
	if depth > 16 {
		return
	}
	for _, item := range values(raw) {
		m, ok := item.(map[string]any)
		if !ok || m["enabled"] == false {
			continue
		}
		service := textField(m, "action", "service")
		if service == "" && m["domain"] != nil {
			service = textField(m, "domain") + "." + textField(m, "type")
		}
		if validID.MatchString(service) {
			switch domain(service) {
			case "lock", "cover", "light", "switch", "scene", "script", "fan", "media_player", "climate", "alarm_control_panel":
				target, _ := m["target"].(map[string]any)
				data, _ := m["data"].(map[string]any)
				var ids []string
				for _, src := range []map[string]any{target, data, m} {
					for _, v := range values(src["entity_id"]) {
						if id, ok := v.(string); ok && validID.MatchString(id) && !slices.Contains(ids, id) {
							ids = append(ids, id)
						}
					}
				}
				if len(ids) > 0 {
					service += " " + strings.Join(ids, ", ")
				}
				if !slices.Contains(a.Actions, service) {
					a.Actions = append(a.Actions, service)
				}
			}
		}
		if m["if"] != nil || m["choose"] != nil || m["repeat"] != nil || m["condition"] != nil {
			a.Conditional = true
		}
		for _, k := range []string{"then", "else", "choose", "default", "repeat", "sequence", "parallel"} {
			a.collect(m[k], depth+1)
		}
	}
}

func (a *Automation) project(def map[string]any, sun map[string]string) {
	triggers := def["triggers"]
	if triggers == nil {
		triggers = def["trigger"]
	}
	a.Triggers = readTriggers(triggers, sun)
	a.Conditional = len(values(def["conditions"]))+len(values(def["condition"])) > 0
	steps := def["actions"]
	if steps == nil {
		steps = def["action"]
	}
	a.collect(steps, 0)
}

func (c client) agenda(ctx context.Context) (Agenda, error) {
	var result Agenda
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	token, err := config.ResolveSecret(c.token)
	if err != nil || token == "" {
		return result, errors.New("cannot resolve HCTL_HA_TOKEN")
	}
	c.token = token
	var cfg struct {
		Zone string `json:"time_zone"`
	}
	if err := getJSON(ctx, c, "config", &cfg); err != nil {
		return result, err
	}
	if cfg.Zone == "" {
		return result, errors.New("HA time zone unavailable")
	}
	result = Agenda{At: time.Now().UTC(), Zone: cfg.Zone, Items: []Automation{}}
	sun := map[string]string{}
	body, err := c.request(ctx, "states", nil)
	if err != nil {
		return result, err
	}
	defer body.Close()
	dec := json.NewDecoder(io.LimitReader(body, 64<<20))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('[') {
		return result, errors.New("invalid states array")
	}
	for dec.More() {
		var row struct {
			ID    string `json:"entity_id"`
			State string
			Attr  struct {
				ID      any    `json:"id"`
				Name    string `json:"friendly_name"`
				Last    string `json:"last_triggered"`
				Rising  string `json:"next_rising"`
				Setting string `json:"next_setting"`
			} `json:"attributes"`
		}
		if err := dec.Decode(&row); err != nil {
			return result, errors.New("invalid schedule state")
		}
		if row.ID == "sun.sun" {
			sun["sunrise"] = row.Attr.Rising
			sun["sunset"] = row.Attr.Setting
		}
		if domain(row.ID) != "automation" || !validID.MatchString(row.ID) {
			continue
		}
		id, _ := row.Attr.ID.(string)
		result.Items = append(result.Items, Automation{Entity: Entity{ID: row.ID, Name: row.Attr.Name}, Enabled: row.State == "on", Last: row.Attr.Last, configID: id})
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim(']') {
		return result, errors.New("incomplete automation list")
	}
	origin := uiOrigin()
	// Limit concurrent reads. Missing YAML-only definitions remain visible.
	jobs := make(chan *Automation)
	var wg sync.WaitGroup
	for range min(4, len(result.Items)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for a := range jobs {
				var def map[string]any
				if getJSON(ctx, c, "config/automation/config/"+a.configID, &def) != nil {
					continue
				}
				a.project(def, sun)
				if origin != "" {
					a.Link = origin + "/config/automation/edit/" + a.configID
				}
			}
		}()
	}
dispatch:
	for i := range result.Items {
		if !configKey.MatchString(result.Items[i].configID) {
			continue
		}
		select {
		case jobs <- &result.Items[i]:
		case <-ctx.Done():
			break dispatch
		}
	}
	close(jobs)
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return result, err
	}
	slices.SortFunc(result.Items, func(a, b Automation) int { return strings.Compare(a.Name, b.Name) })
	return result, nil
}

type AgendaCache struct {
	mu   sync.Mutex
	data Agenda
}

func (cache *AgendaCache) Read(ctx context.Context, refresh bool) (Agenda, error) {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return Agenda{}, err
	}
	age := time.Since(cache.data.At)
	if age < 10*time.Second || !refresh && age < 2*time.Minute {
		return cache.data, nil
	}
	c, err := newClient()
	if err != nil {
		return Agenda{}, err
	}
	data, err := c.agenda(ctx)
	if err != nil {
		return Agenda{}, err
	}
	cache.data = data
	return data, nil
}

func (c client) schedules(ctx context.Context, out io.Writer, j bool) error {
	a, err := c.agenda(ctx)
	if err != nil {
		return err
	}
	if j {
		return output.PrintJSON(out, a)
	}
	fmt.Fprintln(out, "Home Assistant ·", a.Zone)
	var rows [][]string
	for _, item := range a.Items {
		var labels []string
		for _, tr := range item.Triggers {
			l := tr.Kind
			if tr.At != "" {
				l = tr.At + " " + strings.Join(tr.Days, ",")
			}
			if tr.Offset != 0 {
				l += " " + strconv.Itoa(tr.Offset) + "s"
			}
			labels = append(labels, l)
		}
		status := "Off"
		if item.Enabled {
			status = "On"
		}
		rows = append(rows, []string{status, output.SanitizeLabel(item.Name), strings.Join(labels, ", "), strings.Join(item.Actions, " · ")})
	}
	output.Table(out, []string{"ENABLED", "AUTOMATION", "TRIGGER", "ACTIONS"}, rows)
	return nil
}
