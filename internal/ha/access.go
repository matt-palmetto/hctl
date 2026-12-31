package ha

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"

	"github.com/dhh/hctl/internal/complete"
	"github.com/dhh/hctl/internal/output"
)

// Access is separate from general HA control. Garage covers must be identified
// by the integration, not by matching "door" in a friendly name.
type Access string

const (
	Garage Access = "cover"
	Locks  Access = "lock"
)

func (a Access) usage() string {
	if a == Garage {
		return "hctl garage status | hctl garage open|close cover.id --confirm"
	}
	return "hctl locks status | hctl locks lock|unlock lock.id --confirm"
}

func (a Access) accepts(s State) bool {
	return domain(s.ID) == string(a) && (a != Garage || s.Class == "garage")
}

func (a Access) Run(ctx context.Context, args []string) error {
	return a.run(ctx, args, os.Stdout)
}

func (a Access) run(ctx context.Context, args []string, w io.Writer) error {
	args, j := output.ExtractJSONFlag(args)
	if len(args) == 1 && (args[0] == "help" || args[0] == "--help" || args[0] == "-h") {
		fmt.Fprintln(w, a.usage())
		return nil
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	if len(args) == 0 || len(args) == 1 && args[0] == "status" {
		list, err := c.list(ctx, string(a), false)
		if err != nil {
			return err
		}
		list = slices.DeleteFunc(list, func(s State) bool { return !a.accepts(s) })
		if j {
			return output.PrintJSON(w, list)
		}
		var rows [][]string
		for _, s := range list {
			rows = append(rows, []string{s.ID, output.SanitizeLabel(s.Name), output.SanitizeLabel(s.State), s.LastChanged})
		}
		output.Table(w, []string{"ENTITY", "NAME", "STATE", "LAST CHANGED"}, rows)
		return nil
	}
	if len(args) != 3 || args[2] != "--confirm" || domain(args[1]) != string(a) || !c.access[args[1]] {
		return errors.New(a.usage() + " (requires HCTL_HA_ACCESS)")
	}
	action, id := args[0], args[1]
	list, err := c.list(ctx, id, false)
	if err != nil {
		return err
	}
	if len(list) != 1 || !a.accepts(list[0]) || !slices.Contains(accessActions(list[0]), action) {
		return errors.New("access action unavailable for the current device state")
	}
	if err := c.call(ctx, action, id); err != nil {
		return err
	}
	if j {
		return output.PrintJSON(w, map[string]string{"entity_id": id, "action": action, "status": "accepted"})
	}
	fmt.Fprintf(w, "Accepted: %s %s. Check status for completion.\n", action, id)
	return nil
}

func accessActions(s State) []string {
	switch {
	case Garage.accepts(s) && s.State == "closed" && s.Features&1 != 0:
		return []string{"open"}
	case Garage.accepts(s) && s.State == "open" && s.Features&2 != 0:
		return []string{"close"}
	case Locks.accepts(s) && s.State == "locked":
		return []string{"unlock"}
	case Locks.accepts(s) && s.State == "unlocked":
		return []string{"lock"}
	}
	return nil
}

func (a Access) Complete(args []string) {
	var items []complete.Candidate
	prefix := ""
	if len(args) > 0 {
		prefix = args[len(args)-1]
	}
	if len(args) <= 1 {
		words := []string{"status", "lock", "unlock"}
		if a == Garage {
			words = []string{"status", "open", "close"}
		}
		for _, word := range words {
			items = append(items, complete.Candidate{Value: word})
		}
	} else if len(args) == 2 && args[0] != "status" {
		if c, err := newClient(); err == nil {
			for id := range c.access {
				if domain(id) == string(a) {
					items = append(items, complete.Candidate{Value: id})
				}
			}
		}
	}
	complete.Print(os.Stdout, prefix, items)
}
