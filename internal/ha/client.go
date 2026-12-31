// Package ha exposes Home Assistant entities without duplicating its automations.
package ha

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/dhh/hctl/internal/config"
)

type client struct {
	base, token string
	control     map[string]bool
	access      map[string]bool
}

func IsConfigured() bool {
	return os.Getenv("HCTL_HA_URL") != "" && os.Getenv("HCTL_HA_TOKEN") != ""
}

func newClient() (client, error) {
	if !IsConfigured() {
		return client{}, errors.New("set HCTL_HA_URL and HCTL_HA_TOKEN")
	}
	u, err := url.Parse(os.Getenv("HCTL_HA_URL"))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" ||
		u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery {
		return client{}, errors.New("HCTL_HA_URL must be an HTTP(S) base URL without credentials, query or fragment")
	}
	c := client{
		base:    strings.TrimRight(u.String(), "/"),
		token:   strings.TrimSpace(os.Getenv("HCTL_HA_TOKEN")),
		control: make(map[string]bool),
	}
	if c.token == "" {
		return client{}, errors.New("empty HCTL_HA_TOKEN")
	}
	if ids := os.Getenv("HCTL_HA_CONTROL"); ids != "" {
		for _, id := range strings.Split(ids, ",") {
			id = strings.TrimSpace(id)
			if !validID.MatchString(id) || len(actions(domain(id))) == 0 {
				return client{}, errors.New("HCTL_HA_CONTROL requires exact light, switch, fan, scene or script entity IDs")
			}
			c.control[id] = true
		}
	}
	c.access = make(map[string]bool)
	if ids := os.Getenv("HCTL_HA_ACCESS"); ids != "" {
		for _, id := range strings.Split(ids, ",") {
			id = strings.TrimSpace(id)
			if !validID.MatchString(id) || (domain(id) != "cover" && domain(id) != "lock") {
				return client{}, errors.New("HCTL_HA_ACCESS requires exact lock or garage cover IDs")
			}
			c.access[id] = true
		}
	}
	return c, nil
}

var transport = &http.Client{
	Timeout: 15 * time.Second,
	// Never forward a bearer token or turn a redirected POST into a successful GET.
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func (c client) request(ctx context.Context, path string, body io.Reader) (io.ReadCloser, error) {
	method := http.MethodGet
	if body != nil {
		method = http.MethodPost
	}
	token, err := config.ResolveSecret(c.token)
	if err != nil || token == "" {
		return nil, errors.New("cannot resolve HCTL_HA_TOKEN")
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+"/api/"+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := transport.Do(req)
	if err != nil {
		return nil, fmt.Errorf("home assistant: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("home assistant %s %s: HTTP %d", method, path, resp.StatusCode)
	}
	return resp.Body, nil
}

var validID = regexp.MustCompile(`^[a-z][a-z0-9_]*\.[a-z0-9_]+$`)

func domain(id string) string {
	d, _, _ := strings.Cut(id, ".")
	return d
}

func actions(d string) []string {
	switch d {
	case "light", "switch", "fan":
		return []string{"on", "off"}
	case "scene", "script":
		return []string{"run"}
	}
	return nil
}

func readable(d string) bool {
	switch d {
	case "cover", "lock", "sensor", "binary_sensor", "climate", "media_player":
		return true
	}
	return len(actions(d)) > 0
}

// Entity is the discovery cache. Never persist live values or raw attributes.
type Entity struct {
	ID      string   `json:"entity_id"`
	Name    string   `json:"name,omitempty"`
	Actions []string `json:"actions,omitempty"`
}

type State struct {
	Class      string `json:"device_class,omitempty"`
	Features   int    `json:"-"`
	Dimmable   bool   `json:"dimmable,omitempty"`
	Brightness int    `json:"brightness,omitempty"`
	Entity
	State       string `json:"state"`
	LastChanged string `json:"last_changed,omitempty"`
	Unit        string `json:"unit,omitempty"`
}

func (c client) cacheName() string {
	// Scope cached names to the configured instance and credential reference.
	return fmt.Sprintf("ha-%x.json", sha256.Sum256([]byte(c.base+"\x00"+c.token)))
}

func LoadCache() ([]Entity, error) {
	c, err := newClient()
	if err != nil {
		return nil, err
	}
	var entities []Entity
	err = config.LoadCacheJSON(c.cacheName(), &entities)
	if err != nil {
		return nil, err
	}
	// Apply current permissions at read time, even when the cache predates a change.
	for i, e := range entities {
		if c.control[e.ID] {
			entities[i].Actions = actions(domain(e.ID))
		} else {
			entities[i].Actions = nil
		}
	}
	return entities, nil
}

func Sync(ctx context.Context) error {
	c, err := newClient()
	if err != nil {
		return err
	}
	entities := []Entity{}
	err = c.scan(ctx, "", func(s State) {
		entities = append(entities, s.Entity)
	})
	if err != nil {
		return err
	}
	slices.SortFunc(entities, func(a, b Entity) int { return strings.Compare(a.ID, b.ID) })
	return config.SaveCacheJSON(c.cacheName(), entities)
}

func decodeState(dec *json.Decoder) (State, error) {
	var row struct {
		ID          string  `json:"entity_id"`
		State       *string `json:"state"`
		LastChanged string  `json:"last_changed"`
		Attrs       struct {
			Class      string   `json:"device_class"`
			Features   int      `json:"supported_features"`
			Modes      []string `json:"supported_color_modes"`
			Brightness int      `json:"brightness"`
			Name       string   `json:"friendly_name"`
			Unit       string   `json:"unit_of_measurement"`
		} `json:"attributes"`
	}
	if err := dec.Decode(&row); err != nil || row.State == nil || !validID.MatchString(row.ID) {
		return State{}, errors.New("invalid Home Assistant state")
	}
	dimmable := domain(row.ID) == "light" && slices.ContainsFunc(row.Attrs.Modes, func(mode string) bool {
		switch mode {
		case "brightness", "color_temp", "hs", "rgb", "rgbw", "rgbww", "white", "xy":
			return true
		}
		return false
	})
	return State{
		Class: row.Attrs.Class, Features: row.Attrs.Features,
		Dimmable: dimmable, Brightness: row.Attrs.Brightness,
		Entity:      Entity{ID: row.ID, Name: row.Attrs.Name},
		State:       *row.State,
		LastChanged: row.LastChanged,
		Unit:        row.Attrs.Unit,
	}, nil
}

// scan streams a snapshot. Callers publish results only after the whole response validates.
func (c client) scan(ctx context.Context, filter string, visit func(State)) error {
	path := "states"
	single := strings.Contains(filter, ".")
	if filter != "" && (!readable(domain(filter)) || (single && !validID.MatchString(filter))) {
		return errors.New("unsupported Home Assistant domain or entity ID")
	}
	if single {
		path += "/" + filter
	}
	body, err := c.request(ctx, path, nil)
	if err != nil {
		return err
	}
	defer body.Close()
	// Stream one entity at a time, retaining only selected fields.
	dec := json.NewDecoder(io.LimitReader(body, 64<<20))
	if single {
		s, err := decodeState(dec)
		if err != nil || s.ID != filter {
			return errors.New("unexpected Home Assistant entity")
		}
		visit(s)
	} else {
		if tok, err := dec.Token(); err != nil || tok != json.Delim('[') {
			return errors.New("expected Home Assistant states array")
		}
		for dec.More() {
			s, err := decodeState(dec)
			if err != nil {
				return err
			}
			d := domain(s.ID)
			if readable(d) && (filter == "" || filter == d) {
				visit(s)
			}
		}
		if tok, err := dec.Token(); err != nil || tok != json.Delim(']') {
			return errors.New("incomplete Home Assistant states array")
		}
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("unexpected data after Home Assistant states")
	}
	return nil
}
