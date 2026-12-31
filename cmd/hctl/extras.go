package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/dhh/hctl/internal/complete"
	"github.com/dhh/hctl/internal/output"
	"github.com/dhh/hctl/internal/remote"
	"github.com/dhh/hctl/internal/server"
)

type doctorCheck struct {
	Name   string `json:"name"`
	Status string `json:"status"` // ok, warn, fail
	Detail string `json:"detail"`
}

func runDoctor(ctx context.Context, forceLocal bool, houseOverride string, args []string) error {
	_, asJSON := output.ExtractJSONFlag(args)
	var checks []doctorCheck

	// 1. Hub / mode check
	if !forceLocal {
		var h remote.House
		var ok bool
		if houseOverride != "" {
			var err error
			h, _, err = remote.HouseBySlug(houseOverride)
			if err != nil {
				checks = append(checks, doctorCheck{Name: "hub", Status: "fail", Detail: err.Error()})
			} else {
				ok = true
			}
		} else {
			h, ok = remote.ActiveHouse()
		}
		if ok {
			info, dur, err := remote.CheckHub(ctx, h)
			if err != nil {
				checks = append(checks, doctorCheck{Name: "hub:" + h.Name, Status: "fail", Detail: fmt.Sprintf("%s unreachable: %v", h.URL, err)})
			} else {
				principal, _ := info["principal"].(string)
				detail := fmt.Sprintf("%s reachable (%dms)", h.URL, dur.Milliseconds())
				if principal != "" {
					detail = fmt.Sprintf("%s reachable (%dms, client=%s)", h.URL, dur.Milliseconds(), principal)
				}
				checks = append(checks, doctorCheck{
					Name:   "hub:" + h.Name,
					Status: "ok",
					Detail: detail,
				})
			}
		} else if len(checks) == 0 {
			checks = append(checks, doctorCheck{Name: "mode", Status: "ok", Detail: "local"})
		}
	} else {
		checks = append(checks, doctorCheck{Name: "mode", Status: "ok", Detail: "local (--local)"})
	}

	// 2. Local service readiness (meaningful on hub or local machine)
	inv := buildInventory()
	svcChecks := []struct {
		name       string
		configured bool
		cached     bool
	}{
		{"lutron", inv.Lutron.Configured, inv.Lutron.Cached},
		{"pool", inv.Pool.Configured, inv.Pool.Cached},
		{"wiim", inv.WiiM.Configured, inv.WiiM.Cached},
		{"messana", inv.Messana.Configured, inv.Messana.Cached},
		{"august", inv.August.Configured, inv.August.Cached},
		{"ring", inv.Ring.Configured, inv.Ring.Cached},
		{"nest", inv.Nest.Configured, inv.Nest.Cached},
		{"c4", inv.C4.Configured, inv.C4.Cached},
		{"lgtv", inv.LGTV.Configured, inv.LGTV.Cached},
		{"atv", inv.ATV.Configured, inv.ATV.Cached},
		{"adt", inv.ADT.Configured, inv.ADT.Cached},
		{"unifi", inv.UniFi.Configured, inv.UniFi.Cached},
		{"ha", inv.HA.Configured, inv.HA.Cached},
		{"awair", inv.Awair.Configured, inv.Awair.Cached},
		{"kef", inv.KEF.Configured, inv.KEF.Cached},
		{"avr", inv.AVR.Configured, inv.AVR.Cached},
		{"roku", inv.Roku.Configured, len(inv.Roku.Devices) > 0},
		{"sonos", inv.Sonos.Configured, len(inv.Sonos.Devices) > 0},
		{"heos", inv.HEOS.Configured, len(inv.HEOS.Devices) > 0},
	}
	readyCount := 0
	for _, sc := range svcChecks {
		if sc.configured && sc.cached {
			readyCount++
		}
		if sc.configured && !sc.cached {
			checks = append(checks, doctorCheck{Name: "service:" + sc.name, Status: "warn", Detail: "configured but not cached (run 'hctl inventory --sync')"})
		}
	}
	if readyCount > 0 {
		checks = append(checks, doctorCheck{Name: "local-services", Status: "ok", Detail: fmt.Sprintf("%d/%d ready & cached", readyCount, len(svcChecks))})
	}

	// 3. Desktop notification daemon & Omarchy plugin (if present)
	if out, err := exec.CommandContext(ctx, "systemctl", "--user", "is-active", "hctl-notify.service").Output(); err == nil {
		st := strings.TrimSpace(string(out))
		if st == "active" {
			checks = append(checks, doctorCheck{Name: "hctl-notify", Status: "ok", Detail: "systemd user service active"})
		} else {
			checks = append(checks, doctorCheck{Name: "hctl-notify", Status: "warn", Detail: "systemd user service " + st})
		}
	}
	if out, err := exec.CommandContext(ctx, "systemctl", "--user", "is-active", "hctl-serve.service").Output(); err == nil {
		st := strings.TrimSpace(string(out))
		if st == "active" {
			checks = append(checks, doctorCheck{Name: "hctl-serve", Status: "ok", Detail: "systemd user service active"})
		} else {
			checks = append(checks, doctorCheck{Name: "hctl-serve", Status: "warn", Detail: "systemd user service " + st})
		}
	}
	if home, err := os.UserHomeDir(); err == nil {
		if _, err := os.Stat(filepath.Join(home, ".config", "omarchy", "plugins", "dhh.hctl", "manifest.json")); err == nil {
			checks = append(checks, doctorCheck{Name: "omarchy-plugin", Status: "ok", Detail: "dhh.hctl installed"})
		}
	}

	if asJSON {
		return output.PrintJSON(os.Stdout, checks)
	}
	rows := make([][]string, 0, len(checks))
	hasFail := false
	for _, c := range checks {
		if c.Status == "fail" {
			hasFail = true
		}
		rows = append(rows, []string{c.Name, strings.ToUpper(c.Status), c.Detail})
	}
	output.Table(os.Stdout, []string{"CHECK", "STATUS", "DETAIL"}, rows)
	if hasFail {
		return errors.New("doctor found failing checks")
	}
	return nil
}

func runRoutines(ctx context.Context, args []string) error {
	args, asJSON := output.ExtractJSONFlag(args)
	if len(args) > 0 && (args[0] == "-h" || args[0] == "--help" || args[0] == "help") {
		fmt.Print(`hctl routines — deterministic multi-step house routines

Usage:
  hctl routines [list] [--json]                                  List saved routines
  hctl routines run <name|slug> [--json]                         Execute routine steps directly
  hctl routines save <name> -- <cmd...> [; <cmd...>]             Save a routine (separate steps with ';')
  hctl routines capture <name> [--rooms r1,r2] [--shades]        Snapshot current lights/shades into a routine
  hctl routines delete <name|slug>                               Delete a routine
`)
		return nil
	}

	store, err := server.NewStore("")
	if err != nil {
		return err
	}
	sub := "list"
	if len(args) > 0 {
		sub = args[0]
		args = args[1:]
	}

	switch sub {
	case "list", "ls":
		list := store.ListRoutines()
		if asJSON {
			if list == nil {
				list = []server.Routine{}
			}
			return output.PrintJSON(os.Stdout, list)
		}
		if len(list) == 0 {
			fmt.Println("No saved deterministic routines. Save one with: hctl routines save \"Movie Time\" -- lutron light set theater 10 ; c4 room theater source theater/appletv")
			return nil
		}
		rows := make([][]string, 0, len(list))
		for _, r := range list {
			parts := make([]string, 0, len(r.Steps))
			for _, st := range r.Steps {
				parts = append(parts, strings.Join(st, " "))
			}
			rows = append(rows, []string{r.Slug, r.Name, strings.Join(parts, " ; ")})
		}
		output.Table(os.Stdout, []string{"SLUG", "NAME", "STEPS"}, rows)
		return nil

	case "run":
		if len(args) < 1 {
			return errors.New("usage: hctl routines run <name|slug>")
		}
		query := strings.Join(args, " ")
		rt, ok := store.GetRoutine(query)
		if !ok {
			return fmt.Errorf("no routine matching %q", query)
		}
		res := server.RunRoutine(ctx, rt, "routine", nil)
		if asJSON {
			return output.PrintJSON(os.Stdout, res)
		}
		fmt.Printf("Routine %s:\n", res.Routine)
		for _, a := range res.Actions {
			mark := "✓"
			if !a.OK {
				mark = "✗"
			}
			fmt.Printf("  %s %s -> %s\n", mark, a.Command, a.Output)
		}
		if !res.OK {
			return errors.New("one or more routine steps failed")
		}
		return nil

	case "save":
		sep := -1
		for i, a := range args {
			if a == "--" {
				sep = i
				break
			}
		}
		if sep <= 0 || sep+1 >= len(args) {
			return errors.New("usage: hctl routines save <name> -- <cmd...> [; <cmd...>]")
		}
		name := strings.Join(args[:sep], " ")
		var steps [][]string
		var cur []string
		for _, tok := range args[sep+1:] {
			if tok == ";" {
				if len(cur) > 0 {
					steps = append(steps, cur)
					cur = nil
				}
				continue
			}
			cur = append(cur, tok)
		}
		if len(cur) > 0 {
			steps = append(steps, cur)
		}
		rt := server.Routine{Name: name, Steps: steps}
		if err := store.SaveRoutine(rt); err != nil {
			return err
		}
		if asJSON {
			return output.PrintJSON(os.Stdout, rt)
		}
		fmt.Printf("Saved routine %q (%d step(s)).\n", name, len(steps))
		return nil

	case "capture":
		if len(args) < 1 {
			return errors.New("usage: hctl routines capture <name> [--rooms r1,r2] [--shades]")
		}
		var nameParts []string
		var rooms []string
		includeShades := false
		for i := 0; i < len(args); i++ {
			switch args[i] {
			case "--rooms":
				if i+1 < len(args) {
					for _, r := range strings.Split(args[i+1], ",") {
						if r = strings.TrimSpace(r); r != "" {
							rooms = append(rooms, r)
						}
					}
					i++
				}
			case "--shades":
				includeShades = true
			default:
				nameParts = append(nameParts, args[i])
			}
		}
		name := strings.Join(nameParts, " ")
		if name == "" {
			return errors.New("routine name is required")
		}
		steps, err := server.CaptureRoutineSteps(ctx, nil, rooms, includeShades)
		if err != nil {
			return err
		}
		rt := server.Routine{Name: name, Steps: steps}
		if err := store.SaveRoutine(rt); err != nil {
			return err
		}
		if asJSON {
			return output.PrintJSON(os.Stdout, rt)
		}
		fmt.Printf("Captured routine %q (%d step(s)).\n", name, len(steps))
		return nil

	case "delete", "rm":
		if len(args) < 1 {
			return errors.New("usage: hctl routines delete <name|slug>")
		}
		ok, err := store.DeleteRoutine(strings.Join(args, " "))
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("no routine matching %q", strings.Join(args, " "))
		}
		if asJSON {
			return output.PrintJSON(os.Stdout, map[string]bool{"deleted": true})
		}
		fmt.Printf("Deleted routine %q.\n", strings.Join(args, " "))
		return nil

	default:
		// Shorthand: `hctl routines <slug>` runs it directly if it matches.
		if rt, ok := store.GetRoutine(strings.Join(append([]string{sub}, args...), " ")); ok {
			res := server.RunRoutine(ctx, rt, "routine", nil)
			if asJSON {
				return output.PrintJSON(os.Stdout, res)
			}
			for _, a := range res.Actions {
				mark := "✓"
				if !a.OK {
					mark = "✗"
				}
				fmt.Printf("  %s %s -> %s\n", mark, a.Command, a.Output)
			}
			if !res.OK {
				return errors.New("one or more routine steps failed")
			}
			return nil
		}
		return fmt.Errorf("unknown routines action %q (use list, run, save, or delete)", sub)
	}
}

func completeRoutines(args []string, prefix string) {
	if len(args) <= 1 {
		complete.Print(os.Stdout, prefix, []complete.Candidate{
			{Value: "list", Desc: "List saved routines"},
			{Value: "run", Desc: "Run a routine"},
			{Value: "save", Desc: "Save a routine"},
			{Value: "capture", Desc: "Capture current room lights/shades into a routine"},
			{Value: "delete", Desc: "Delete a routine"},
		})
		return
	}
	if len(args) == 2 && (args[0] == "run" || args[0] == "delete" || args[0] == "rm") {
		if store, err := server.NewStore(""); err == nil {
			var cands []complete.Candidate
			for _, r := range store.ListRoutines() {
				cands = append(cands, complete.Candidate{Value: r.Slug, Desc: r.Name})
			}
			complete.Print(os.Stdout, prefix, cands)
		}
	}
}

func runRules(ctx context.Context, args []string) error {
	args, asJSON := output.ExtractJSONFlag(args)
	if len(args) > 0 && (args[0] == "-h" || args[0] == "--help" || args[0] == "help") {
		fmt.Print(`hctl rules — event, sunrise/sunset, and scheduled house automations

Usage:
  hctl rules [list] [--json]
  hctl rules add <name> --sun <sunrise|sunset> [--offset -15] --routine <slug>
  hctl rules add <name> --time <HH:MM> --routine <slug>
  hctl rules add <name> --event <source:kind[:device[:value]]> --routine <slug>
  hctl rules enable|disable|delete <name|slug>
`)
		return nil
	}
	store, err := server.NewStore("")
	if err != nil {
		return err
	}
	cfg, _ := server.LoadConfig()
	re, err := server.NewRuleEngine("", store, nil, nil, cfg.Latitude, cfg.Longitude, nil)
	if err != nil {
		return err
	}
	sub := "list"
	if len(args) > 0 {
		sub = args[0]
		args = args[1:]
	}
	switch sub {
	case "list", "ls":
		list := re.List()
		if asJSON {
			return output.PrintJSON(os.Stdout, list)
		}
		if len(list) == 0 {
			fmt.Println("No automation rules configured.")
			return nil
		}
		rows := make([][]string, 0, len(list))
		for _, r := range list {
			st := "off"
			if r.Enabled {
				st = "on"
			}
			trig := r.Trigger
			switch r.Trigger {
			case "sun":
				trig = fmt.Sprintf("%s (%+dm)", r.SunEvent, r.OffsetMin)
			case "schedule":
				trig = "daily " + r.Time
			case "event":
				trig = fmt.Sprintf("%s:%s %s %s", r.Source, r.Kind, r.Device, r.Value)
			}
			act := r.Routine
			if act == "" && len(r.Steps) > 0 {
				act = fmt.Sprintf("%d step(s)", len(r.Steps))
			}
			rows = append(rows, []string{r.Slug, st, strings.TrimSpace(trig), act})
		}
		output.Table(os.Stdout, []string{"SLUG", "STATE", "TRIGGER", "ACTION"}, rows)
		return nil

	case "add", "save":
		var nameParts []string
		rule := server.Rule{Enabled: true}
		for i := 0; i < len(args); i++ {
			switch args[i] {
			case "--sun":
				if i+1 < len(args) {
					rule.Trigger = "sun"
					rule.SunEvent = args[i+1]
					i++
				}
			case "--offset":
				if i+1 < len(args) {
					_, _ = fmt.Sscanf(args[i+1], "%d", &rule.OffsetMin)
					i++
				}
			case "--time":
				if i+1 < len(args) {
					rule.Trigger = "schedule"
					rule.Time = args[i+1]
					i++
				}
			case "--event":
				if i+1 < len(args) {
					rule.Trigger = "event"
					parts := strings.Split(args[i+1], ":")
					if len(parts) > 0 {
						rule.Source = parts[0]
					}
					if len(parts) > 1 {
						rule.Kind = parts[1]
					}
					if len(parts) > 2 {
						rule.Device = parts[2]
					}
					if len(parts) > 3 {
						rule.Value = parts[3]
					}
					i++
				}
			case "--routine":
				if i+1 < len(args) {
					rule.Routine = args[i+1]
					i++
				}
			case "--disabled":
				rule.Enabled = false
			default:
				nameParts = append(nameParts, args[i])
			}
		}
		rule.Name = strings.Join(nameParts, " ")
		if err := re.Save(rule); err != nil {
			return err
		}
		if asJSON {
			return output.PrintJSON(os.Stdout, rule)
		}
		fmt.Printf("Saved rule %q.\n", rule.Name)
		return nil

	case "enable", "disable":
		if len(args) < 1 {
			return fmt.Errorf("usage: hctl rules %s <name|slug>", sub)
		}
		ok, err := re.SetEnabled(strings.Join(args, " "), sub == "enable")
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("no rule matching %q", strings.Join(args, " "))
		}
		fmt.Printf("Rule %q -> %sd.\n", strings.Join(args, " "), sub)
		return nil

	case "delete", "rm":
		if len(args) < 1 {
			return errors.New("usage: hctl rules delete <name|slug>")
		}
		ok, err := re.Delete(strings.Join(args, " "))
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("no rule matching %q", strings.Join(args, " "))
		}
		fmt.Printf("Deleted rule %q.\n", strings.Join(args, " "))
		return nil

	default:
		return fmt.Errorf("unknown rules action %q", sub)
	}
}
