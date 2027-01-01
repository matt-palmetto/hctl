// Package player provides local media transports. Each service has its own
// config and command set. Only registration and presentation are shared.
package player

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/dhh/hctl/internal/complete"
	"github.com/dhh/hctl/internal/config"
	"github.com/dhh/hctl/internal/output"
)

type Service string

const (
	Roku  Service = "roku"
	Sonos Service = "sonos"
	HEOS  Service = "heos"
)

type Device struct {
	Name string `json:"name"`
	Slug string `json:"slug"`
	IP   string `json:"ip"`
}

type Inventory struct {
	Configured bool     `json:"configured"`
	Devices    []Device `json:"devices,omitempty"`
	Commands   []string `json:"commands"`
}

func (s Service) commands() []string {
	switch s {
	case Roku:
		return []string{"status", "toggle", "home", "back", "up", "down", "left", "right", "select"}
	case Sonos:
		return []string{"status", "play", "pause", "next", "prev"}
	case HEOS:
		return []string{"status", "play", "pause", "stop"}
	}
	return nil
}

func (s Service) usage() string {
	return fmt.Sprintf("hctl %s add <name> <private-ip> | remove <player> | list | %s <player> [--json]", s, strings.Join(s.commands(), "|"))
}

func (s Service) load() ([]Device, error) {
	list := []Device{}
	err := config.LoadOptional(string(s), &list)
	return list, err
}

func (s Service) Inventory() Inventory {
	list, _ := s.load()
	return Inventory{Configured: len(list) > 0, Devices: list, Commands: []string{fmt.Sprintf("hctl %s list [--json]", s), fmt.Sprintf("hctl %s %s <player> [--json]", s, strings.Join(s.commands(), "|"))}}
}

func (s Service) IsConfigured() bool {
	list, _ := s.load()
	return len(list) > 0
}

func privateIP(ip string) bool {
	addr, err := netip.ParseAddr(ip)
	return err == nil && addr.Zone() == "" && addr.IsPrivate() && !addr.Is4In6()
}

func find(list []Device, name string) (int, error) {
	slug := output.Slug(name)
	index := -1
	for i, d := range list {
		if d.Slug == slug && slug != "" {
			if index != -1 {
				return -1, fmt.Errorf("ambiguous player %q", slug)
			}
			index = i
		}
	}
	if index < 0 {
		return -1, fmt.Errorf("unknown player %q", slug)
	}
	return index, nil
}

func (s Service) register(name, ip string) (Device, error) {
	var result Device
	err := config.WithLock(string(s), func() error {
		list, err := s.load()
		if err != nil {
			return err
		}
		if ip == "" {
			i, err := find(list, name)
			if err != nil {
				return err
			}
			result = list[i]
			list = slices.Delete(list, i, i+1)
		} else {
			slug := output.Slug(name)
			if slug == "" || !privateIP(ip) {
				return errors.New(s.usage())
			}
			for _, d := range list {
				if d.Slug == slug {
					return fmt.Errorf("player %q already exists", slug)
				}
			}
			result = Device{Name: output.SanitizeLabel(name), Slug: slug, IP: ip}
			list = append(list, result)
			slices.SortFunc(list, func(a, b Device) int { return strings.Compare(a.Slug, b.Slug) })
		}
		return config.Save(string(s), list)
	})
	return result, err
}

func (s Service) Run(ctx context.Context, args []string) error {
	return s.run(ctx, args, os.Stdout)
}

func (s Service) run(ctx context.Context, args []string, w io.Writer) error {
	args, j := output.ExtractJSONFlag(args)
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" || args[0] == "help" {
		fmt.Fprintln(w, s.usage())
		return nil
	}
	cmd := args[0]
	if cmd == "add" || cmd == "remove" {
		var ip string
		if cmd == "add" {
			if len(args) != 3 || !privateIP(args[2]) {
				return errors.New(s.usage())
			}
			ip = args[2]
		} else if len(args) != 2 {
			return errors.New(s.usage())
		}
		device, err := s.register(args[1], ip)
		if err != nil {
			return err
		}
		if j {
			return output.PrintJSON(w, device)
		}
		fmt.Fprintln(w, device.Slug)
		return nil
	}
	list, err := s.load()
	if err != nil {
		return err
	}
	if cmd == "list" && len(args) == 1 {
		if j {
			return output.PrintJSON(w, list)
		}
		var rows [][]string
		for _, d := range list {
			rows = append(rows, []string{d.Slug, d.Name, d.IP})
		}
		output.Table(w, []string{"PLAYER", "NAME", "IP"}, rows)
		return nil
	}
	if len(args) != 2 || !slices.Contains(s.commands(), cmd) {
		return errors.New(s.usage())
	}
	i, err := find(list, args[1])
	if err != nil {
		return err
	}
	d := list[i]
	if !privateIP(d.IP) {
		return errors.New("player requires a private IP address")
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	var value string
	switch s {
	case Roku:
		value, err = roku(ctx, d.IP, cmd)
	case Sonos:
		value, err = sonos(ctx, d.IP, cmd)
	case HEOS:
		value, err = heos(ctx, d.IP, cmd)
	}
	if err != nil {
		return fmt.Errorf("%s %s: %w", s, d.Slug, err)
	}
	field := "state"
	if cmd != "status" {
		field, value = "accepted", cmd
	} else if s == Roku {
		field = "app"
	}
	if j {
		return output.PrintJSON(w, map[string]string{"slug": d.Slug, field: value})
	}
	fmt.Fprintf(w, "%s  %s  %s\n", d.Slug, field, output.SanitizeLabel(value))
	return nil
}

func (s Service) Complete(args []string) {
	prefix := ""
	if len(args) > 0 {
		prefix = args[len(args)-1]
	}
	var candidates []complete.Candidate
	if len(args) <= 1 {
		for _, cmd := range append(s.commands(), "add", "remove", "list") {
			candidates = append(candidates, complete.Candidate{Value: cmd, Desc: string(s)})
		}
	} else if len(args) == 2 && args[0] != "add" {
		list, _ := s.load()
		for _, d := range list {
			candidates = append(candidates, complete.Candidate{Value: d.Slug, Desc: d.Name})
		}
	}
	complete.Print(os.Stdout, prefix, candidates)
}
