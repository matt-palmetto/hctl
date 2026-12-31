package ha

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"strconv"
	"strings"

	"github.com/dhh/hctl/internal/config"
	"github.com/dhh/hctl/internal/output"
)

// Scenes are ordinary single-step routines. Only on/off and light brightness
// cross this boundary. Never accept user-supplied service JSON or area targets.
type targetState struct {
	State      string `json:"state"`
	Brightness int    `json:"brightness,omitempty"`
}

func (c client) scene(args []string) (map[string]targetState, error) {
	if len(args) == 0 || len(args) > 128 {
		return nil, errors.New("a scene requires 1–128 targets")
	}
	targets := make(map[string]targetState, len(args))
	for _, arg := range args {
		id, v, _ := strings.Cut(arg, "=")
		if !c.control[id] || (domain(id) != "light" && domain(id) != "switch") {
			return nil, errors.New("scenes require exact authorized light or switch IDs")
		}
		if _, ok := targets[id]; ok {
			return nil, fmt.Errorf("duplicate scene target %s", id)
		}
		t := targetState{State: v}
		if v != "on" && v != "off" {
			level, err := strconv.Atoi(strings.TrimSuffix(v, "%"))
			if domain(id) != "light" || err != nil || level < 1 || level > 100 || v != strconv.Itoa(level)+"%" {
				return nil, fmt.Errorf("%s requires on, off, or a light level of 1%%–100%%", id)
			}
			t = targetState{"on", (level*255 + 50) / 100}
		}
		targets[id] = t
	}
	return targets, nil
}

// ValidateScene checks the hub's allowlist without contacting any devices.
func ValidateScene(args []string) error {
	c, err := newClient()
	if err != nil {
		return err
	}
	_, err = c.scene(args)
	return err
}

func (c client) apply(ctx context.Context, args []string, out io.Writer, j bool) error {
	targets, err := c.scene(args)
	if err != nil {
		return err
	}
	c.token, err = config.ResolveSecret(c.token)
	if err != nil || c.token == "" {
		return errors.New("cannot resolve HCTL_HA_TOKEN")
	}
	// Check the entire set in one read before sending any action.
	pending := maps.Clone(targets)
	err = c.scan(ctx, "", func(s State) {
		target, ok := pending[s.ID]
		if ok && (s.State == "on" || s.State == "off") && (target.Brightness == 0 || s.Dimmable) {
			delete(pending, s.ID)
		}
	})
	if err != nil {
		return err
	}
	if len(pending) != 0 {
		return errors.New("scene has missing, unavailable or incompatible targets; no changes sent")
	}
	if err := c.postService(ctx, "scene/apply", map[string]any{"entities": targets}); err != nil {
		return err
	}
	if j {
		return output.PrintJSON(out, map[string]any{"status": "accepted", "targets": len(targets)})
	}
	fmt.Fprintf(out, "Scene accepted for %d targets\n", len(targets))
	return nil
}
