package server

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/dhh/hctl/internal/audit"
	"github.com/dhh/hctl/internal/config"
	"github.com/dhh/hctl/internal/ha"
	"github.com/dhh/hctl/internal/lutron"
	"github.com/dhh/hctl/internal/output"
)

type ActionResult struct {
	Command string `json:"command"`
	Output  string `json:"output"`
	OK      bool   `json:"ok"`
}

// Routine is a deterministic sequence of hctl commands executed directly in Go.
type Routine struct {
	Name  string     `json:"name"`
	Slug  string     `json:"slug"`
	Steps [][]string `json:"steps"`
}

type RoutineResult struct {
	Routine string         `json:"routine"`
	OK      bool           `json:"ok"`
	Actions []ActionResult `json:"actions"`
}

type Store struct {
	mu           sync.Mutex
	routinesPath string
}

func NewStore(dir string) (*Store, error) {
	if dir == "" {
		cfgDir, err := config.ConfigDir()
		if err != nil {
			return nil, err
		}
		dir = cfgDir
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return &Store{
		routinesPath: filepath.Join(dir, "routines.json"),
	}, nil
}

func (s *Store) loadRoutinesLocked() ([]Routine, error) {
	b, err := os.ReadFile(s.routinesPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var list []Routine
	if err := json.Unmarshal(b, &list); err != nil {
		return nil, err
	}
	return list, nil
}

func (s *Store) saveRoutinesLocked(list []Routine) error {
	sort.Slice(list, func(i, j int) bool { return list[i].Slug < list[j].Slug })
	b, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	return config.WriteFileAtomic(s.routinesPath, append(b, '\n'), 0o600, 0o700)
}

func (s *Store) ListRoutines() []Routine {
	s.mu.Lock()
	defer s.mu.Unlock()
	list, _ := s.loadRoutinesLocked()
	return list
}

func (s *Store) RoutineNames() []string {
	list := s.ListRoutines()
	names := make([]string, 0, len(list))
	for _, r := range list {
		names = append(names, r.Name)
	}
	return names
}

func (s *Store) GetRoutine(query string) (Routine, bool) {
	qSlug := output.Slug(query)
	if qSlug == "" {
		return Routine{}, false
	}
	for _, r := range s.ListRoutines() {
		if r.Slug == qSlug || strings.EqualFold(r.Name, strings.TrimSpace(query)) {
			return r, true
		}
	}
	return Routine{}, false
}

var errRoutineChanged = errors.New("routine already exists or changed; refresh and try again")

func (r Routine) revision() string {
	b, _ := json.Marshal(r)
	return fmt.Sprintf(`"%x"`, sha256.Sum256(b))
}

func (s *Store) SaveRoutine(r Routine) error { return s.saveRoutine(r, "", false) }

func (s *Store) saveRoutine(r Routine, match string, create bool) error {
	r.Name = strings.TrimSpace(r.Name)
	if r.Name == "" {
		return errors.New("routine name is required")
	}
	r.Slug = output.Slug(r.Name)
	if r.Slug == "" {
		return errors.New("routine name must contain letters or digits")
	}
	if len(r.Steps) == 0 {
		return errors.New("routine must contain at least one step")
	}
	for _, step := range r.Steps {
		if err := ValidateExecArgs(step, false); err != nil {
			return err
		}
		// Prevent recursive routine/rule invocation inside routine steps.
		clean, _ := output.ExtractJSONFlag(step)
		if len(clean) > 0 {
			cmd := strings.ToLower(strings.TrimSpace(clean[0]))
			if cmd == "ha" && len(clean) > 1 && clean[1] == "apply" {
				if err := ha.ValidateScene(clean[2:]); err != nil {
					return err
				}
			}
			if cmd == "routines" || cmd == "routine" || cmd == "rules" || cmd == "rule" {
				return fmt.Errorf("routine step cannot invoke %q", clean[0])
			}
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := s.loadRoutinesLocked()
	if err != nil {
		return err
	}
	updated := false
	for i := range list {
		if list[i].Slug == r.Slug {
			if create || (match != "" && list[i].revision() != match) {
				return errRoutineChanged
			}
			list[i] = r
			updated = true
			break
		}
	}
	if !updated {
		if match != "" {
			return errRoutineChanged
		}
		list = append(list, r)
	}
	return s.saveRoutinesLocked(list)
}

func (s *Store) DeleteRoutine(query string) (bool, error) { return s.deleteRoutine(query, "") }

func (s *Store) deleteRoutine(query, match string) (bool, error) {
	qSlug := output.Slug(query)
	if qSlug == "" {
		return false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := s.loadRoutinesLocked()
	if err != nil {
		return false, err
	}
	out := make([]Routine, 0, len(list))
	deleted := false
	for _, r := range list {
		if r.Slug == qSlug || strings.EqualFold(r.Name, strings.TrimSpace(query)) {
			if match != "" && r.revision() != match {
				return false, errRoutineChanged
			}
			deleted = true
			continue
		}
		out = append(out, r)
	}
	if !deleted {
		if match != "" {
			return false, errRoutineChanged
		}
		return false, nil
	}
	return true, s.saveRoutinesLocked(out)
}

// RunRoutine executes each validated step in r against the local hctl binary.
func RunRoutine(ctx context.Context, r Routine, source string, execFn func(context.Context, []string) (string, error)) RoutineResult {
	if source == "" {
		source = "routine"
	}
	if execFn == nil {
		bin, err := os.Executable()
		if err != nil {
			bin = "hctl"
		}
		execFn = func(cctx context.Context, args []string) (string, error) {
			tctx, cancel := context.WithTimeout(cctx, 20*time.Second)
			defer cancel()
			cmd := exec.CommandContext(tctx, bin, append([]string{"--local"}, args...)...)
			cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
			cmd.WaitDelay = 3 * time.Second
			cmd.Env = append(os.Environ(), "HCTL_AUDIT_SOURCE="+source)
			buf := &limitedBuffer{limit: 256 * 1024}
			cmd.Stdout = buf
			cmd.Stderr = buf
			err := cmd.Run()
			return strings.TrimSpace(buf.String()), err
		}
	}

	var actions []ActionResult
	allOK := true
	for _, step := range r.Steps {
		cmdStr := "hctl " + strings.Join(step, " ")
		if err := ValidateExecArgs(step, false); err != nil {
			actions = append(actions, ActionResult{Command: cmdStr, Output: err.Error(), OK: false})
			allOK = false
			continue
		}
		if IsPhysicalEntryAction(step) {
			audit.RecordIntent("hctl", step[0], step[1:])
		}
		out, err := execFn(ctx, step)
		if err != nil {
			if out == "" {
				out = err.Error()
			}
			actions = append(actions, ActionResult{Command: cmdStr, Output: out, OK: false})
			allOK = false
			continue
		}
		if out == "" {
			out = "ok"
		}
		actions = append(actions, ActionResult{Command: cmdStr, Output: out, OK: true})
	}
	return RoutineResult{
		Routine: r.Name,
		OK:      allOK,
		Actions: actions,
	}
}

// CaptureRoutineSteps snapshots current Lutron light/shade levels for the requested rooms
// (or all currently active lights if rooms is empty) into deterministic routine steps.
func CaptureRoutineSteps(ctx context.Context, stateHub *StateHub, rooms []string, includeShades bool) ([][]string, error) {
	top, err := lutron.LoadCachedTopology()
	if err != nil {
		return nil, fmt.Errorf("load lutron topology: %w", err)
	}
	roomFilter := make(map[string]bool, len(rooms))
	for _, r := range rooms {
		if s := output.Slug(r); s != "" {
			roomFilter[s] = true
		}
	}

	var levels map[string]float64
	if stateHub != nil {
		snap := stateHub.Snapshot()
		if snap.LutronSynced && len(snap.LutronLevels) > 0 {
			levels = snap.LutronLevels
		}
	}
	if levels == nil {
		lip, err := lutron.DialConfigured(ctx)
		if err != nil {
			return nil, err
		}
		defer lip.Close()
		var ids []int
		idToSlug := map[int]string{}
		for _, o := range top.Outputs {
			if o.Kind != "light" && (!includeShades || o.Kind != "shade") {
				continue
			}
			if len(roomFilter) > 0 && !roomFilter[output.Slug(o.Room)] {
				continue
			}
			ids = append(ids, o.ID)
			idToSlug[o.ID] = o.Slug
		}
		raw := lip.GetOutputLevels(ids)
		levels = make(map[string]float64, len(raw))
		for id, lvl := range raw {
			if sl, ok := idToSlug[id]; ok {
				levels[sl] = math.Round(lvl)
			}
		}
	}

	var steps [][]string
	for _, o := range top.Outputs {
		if o.Kind != "light" && (!includeShades || o.Kind != "shade") {
			continue
		}
		if len(roomFilter) > 0 && !roomFilter[output.Slug(o.Room)] {
			continue
		}
		lvl, ok := levels[o.Slug]
		if !ok {
			continue
		}
		// When capturing house-wide (no rooms specified), only record non-zero lights so the routine stays concise.
		if len(roomFilter) == 0 && o.Kind == "light" && lvl == 0 {
			continue
		}
		if o.Kind == "light" {
			steps = append(steps, []string{"lutron", "light", "set", o.Slug, strconv.Itoa(int(math.Round(lvl)))})
		} else {
			steps = append(steps, []string{"lutron", "shade", "set", o.Slug, strconv.Itoa(int(math.Round(lvl)))})
		}
	}
	if len(steps) == 0 {
		return nil, errors.New("no matching active lights or shades found to capture")
	}
	return steps, nil
}
