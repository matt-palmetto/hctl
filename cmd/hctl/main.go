package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/dhh/hctl"
	"github.com/dhh/hctl/internal/adt"
	"github.com/dhh/hctl/internal/atv"
	"github.com/dhh/hctl/internal/audit"
	"github.com/dhh/hctl/internal/august"
	"github.com/dhh/hctl/internal/avr"
	"github.com/dhh/hctl/internal/awair"
	"github.com/dhh/hctl/internal/c4"
	"github.com/dhh/hctl/internal/complete"
	"github.com/dhh/hctl/internal/ha"
	"github.com/dhh/hctl/internal/kef"
	"github.com/dhh/hctl/internal/lgtv"
	"github.com/dhh/hctl/internal/lutron"
	"github.com/dhh/hctl/internal/messana"
	"github.com/dhh/hctl/internal/nest"
	"github.com/dhh/hctl/internal/output"
	"github.com/dhh/hctl/internal/player"
	"github.com/dhh/hctl/internal/pool"
	"github.com/dhh/hctl/internal/remote"
	"github.com/dhh/hctl/internal/ring"
	"github.com/dhh/hctl/internal/server"
	"github.com/dhh/hctl/internal/unifi"
	"github.com/dhh/hctl/internal/wiim"
)

var (
	version = "dev"
	commit  = "unknown"
)

type service struct {
	name       string
	desc       string
	configured func() bool
	run        func(context.Context, []string) error
	complete   func([]string)
}

var services = []service{
	{name: "lutron", desc: "Lutron HomeWorks QS / RA2 lights, shades & doors", configured: lutron.IsConfigured, run: lutron.Run, complete: lutron.Complete},
	{name: "pool", desc: "Jandy iAquaLink pool & spa", configured: pool.IsConfigured, run: pool.Run, complete: pool.Complete},
	{name: "wiim", desc: "WiiM / Linkplay local speakers", configured: wiim.IsConfigured, run: wiim.Run, complete: wiim.Complete},
	{name: "messana", desc: "Messana mControl / mBox HVAC", configured: messana.IsConfigured, run: messana.Run, complete: messana.Complete},
	{name: "august", desc: "August / Yale Access smart locks", configured: august.IsConfigured, run: august.Run, complete: august.Complete},
	{name: "ring", desc: "Ring cameras, doorbells, intercoms & modes", configured: ring.IsConfigured, run: ring.Run, complete: ring.Complete},
	{name: "nest", desc: "Google Home / Nest cameras & devices (SDM)", configured: nest.IsConfigured, run: nest.Run, complete: nest.Complete},
	{name: "c4", desc: "Control4 Director automation, AV rooms & devices", configured: c4.IsConfigured, run: c4.Run, complete: c4.Complete},
	{name: "lgtv", desc: "LG webOS TVs (SSAP + Wake-on-LAN)", configured: lgtv.IsConfigured, run: lgtv.Run, complete: lgtv.Complete},
	{name: "atv", desc: "Apple TVs (Companion via pyatv)", configured: atv.IsConfigured, run: atv.Run, complete: atv.Complete},
	{name: "adt", desc: "ADT Pulse security alarm & sensors", configured: adt.IsConfigured, run: adt.Run, complete: adt.Complete},
	{name: "unifi", desc: "Ubiquiti UniFi Network gateway, switches, APs & clients", configured: unifi.IsConfigured, run: unifi.Run, complete: unifi.Complete},
	{name: "garage", desc: "Garage doors via Home Assistant", configured: ha.IsConfigured, run: ha.Garage.Run, complete: ha.Garage.Complete},
	{name: "locks", desc: "Door locks via Home Assistant", configured: ha.IsConfigured, run: ha.Locks.Run, complete: ha.Locks.Complete},
	{name: "ha", desc: "Home Assistant states, lights, switches, fans, scripts & scenes", configured: ha.IsConfigured, run: ha.Run, complete: ha.Complete},
	{name: "awair", desc: "Awair air quality monitors (CO2, VOC, PM2.5, Local API)", configured: awair.IsConfigured, run: awair.Run, complete: awair.Complete},
	{name: "kef", desc: "KEF W2 local speakers (LSX II, LS50W II, LS60)", configured: kef.IsConfigured, run: kef.Run, complete: kef.Complete},
	{name: "avr", desc: "Integra / Onkyo AV receivers (local eISCP)", configured: avr.IsConfigured, run: avr.Run, complete: avr.Complete},
	{name: "roku", desc: "Roku streaming players and TVs (local ECP)", configured: player.Roku.IsConfigured, run: player.Roku.Run, complete: player.Roku.Complete},
	{name: "sonos", desc: "Sonos speakers (local UPnP)", configured: player.Sonos.IsConfigured, run: player.Sonos.Run, complete: player.Sonos.Complete},
	{name: "heos", desc: "Denon and Marantz players (local HEOS CLI)", configured: player.HEOS.IsConfigured, run: player.HEOS.Run, complete: player.HEOS.Complete},
}

func findService(name string) *service {
	for i := range services {
		if services[i].name == name {
			return &services[i]
		}
	}
	return nil
}

func isLocalOnlyCmd(cmd string) bool {
	switch cmd {
	case "connect", "use", "houses", "notify", "serve", "skill", "completion", "doctor", "version":
		return true
	}
	return false
}

func exitIfErr(err error, args []string) {
	if err != nil {
		_, asJSON := output.ExtractJSONFlag(args)
		output.PrintError(err, asJSON)
		os.Exit(1)
	}
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	args := os.Args[1:]
	forceLocal := false
	houseOverride := ""
	for len(args) > 0 {
		switch {
		case args[0] == "--local":
			forceLocal = true
			args = args[1:]
		case (args[0] == "--house" || args[0] == "-H") && len(args) >= 2:
			houseOverride = args[1]
			args = args[2:]
		default:
			goto parsedFlags
		}
	}
parsedFlags:

	if len(args) > 0 && args[0] == "__complete" {
		if !forceLocal {
			if h, ok := resolveTargetHouse(houseOverride); ok && len(args) > 1 && !isLocalOnlyCmd(args[1]) {
				if remote.CompleteRemote(ctx, h, args[1:]) {
					return
				}
			}
		}
		handleComplete(args[1:])
		return
	}

	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		printOverview(false)
		return
	}

	// Local-only management commands (never proxied to remote hub).
	switch args[0] {
	case "connect":
		exitIfErr(remote.RunConnect(ctx, args[1:]), args[1:])
		return
	case "use":
		exitIfErr(remote.RunUse(args[1:]), args[1:])
		return
	case "houses":
		exitIfErr(remote.RunHouses(args[1:]), args[1:])
		return
	case "notify":
		exitIfErr(remote.RunNotify(ctx, houseOverride, args[1:]), args[1:])
		return
	case "serve":
		exitIfErr(server.Run(ctx, args[1:]), args[1:])
		return
	case "doctor":
		exitIfErr(runDoctor(ctx, forceLocal, houseOverride, args[1:]), args[1:])
		return
	case "skill":
		exitIfErr(runSkill(args[1:]), args[1:])
		return
	case "version", "--version", "-v":
		_, asJSON := output.ExtractJSONFlag(args[1:])
		if asJSON {
			_ = output.PrintJSON(os.Stdout, map[string]string{"version": version, "commit": commit})
		} else {
			fmt.Printf("hctl %s (%s)\n", version, commit)
		}
		return
	case "completion":
		shell := "bash"
		if len(args) > 1 {
			shell = args[1]
		}
		exitIfErr(complete.WriteScript(os.Stdout, shell, "hctl"), nil)
		return
	}

	// If targeting a remote house (--house or active house), proxy transparently over Tailscale HTTPS.
	if !forceLocal {
		if houseOverride != "" {
			h, _, err := remote.HouseBySlug(houseOverride)
			exitIfErr(err, args[1:])
			code, err := remote.Exec(ctx, h, args)
			exitIfErr(err, args[1:])
			os.Exit(code)
		}
		if h, ok := remote.ActiveHouse(); ok {
			code, err := remote.Exec(ctx, h, args)
			exitIfErr(err, args[1:])
			os.Exit(code)
		}
	}

	switch args[0] {
	case "status", "services":
		_, asJSON := output.ExtractJSONFlag(args[1:])
		printOverview(asJSON)
		return
	case "inventory", "discover":
		exitIfErr(runInventory(ctx, args[1:]), args[1:])
		return
	case "audit":
		exitIfErr(audit.Run(args[1:]), args[1:])
		return
	case "routines", "routine":
		exitIfErr(runRoutines(ctx, args[1:]), args[1:])
		return
	case "rules", "rule":
		exitIfErr(runRules(ctx, args[1:]), args[1:])
		return
	}

	if svc := findService(args[0]); svc != nil {
		if server.IsPhysicalEntryAction(args) {
			audit.RecordIntent("hctl", svc.name, args[1:])
		}
		start := time.Now()
		err := svc.run(ctx, args[1:])
		audit.Record("hctl", svc.name, args[1:], time.Since(start), err)
		exitIfErr(err, args[1:])
		return
	}

	// Plugin fallback: delegate `hctl <name> ...` to `hctl-<name>` on $PATH.
	if binPath, err := exec.LookPath("hctl-" + args[0]); err == nil {
		start := time.Now()
		cmd := exec.CommandContext(ctx, binPath, args[1:]...)
		cmd.Stdin = os.Stdin
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		runErr := cmd.Run()
		audit.Record("hctl", args[0], args[1:], time.Since(start), runErr)
		if runErr != nil {
			if ee, ok := runErr.(*exec.ExitError); ok {
				os.Exit(ee.ExitCode())
			}
			os.Exit(1)
		}
		return
	}

	output.PrintError(fmt.Errorf("unknown service %q (run 'hctl help')", args[0]), false)
	os.Exit(1)
}

func resolveTargetHouse(houseOverride string) (remote.House, bool) {
	if houseOverride != "" {
		if h, _, err := remote.HouseBySlug(houseOverride); err == nil {
			return h, true
		}
		return remote.House{}, false
	}
	return remote.ActiveHouse()
}

func printOverview(asJSON bool) {
	type row struct {
		Service    string `json:"service"`
		Configured bool   `json:"configured"`
		Desc       string `json:"description"`
	}
	items := make([]row, 0, len(services))
	for _, s := range services {
		items = append(items, row{Service: s.name, Configured: s.configured(), Desc: s.desc})
	}
	if asJSON {
		_ = output.PrintJSON(os.Stdout, items)
		return
	}
	fmt.Print("hctl — unified smart-home CLI gateway\n\nUsage:\n  hctl [--house <slug>|--local] <service> [args...]\n  hctl inventory [--sync] [--json]   Full house discovery for humans & agents\n  hctl routines [list|run|save|capture] Deterministic multi-step house routines\n  hctl rules [list|add|enable|disable]  Event, sunrise/sunset & scheduled automations\n  hctl connect|use|houses            Connect & switch between Tailscale house hubs\n  hctl notify [--house <slug>]       Stream hub events to desktop notifications\n  hctl doctor [--json]               Verify hub connectivity, caches & services\n  hctl audit [--limit N] [--json]    View audit log of executed commands\n  hctl serve [setup|token|clients]   Run Tailscale remote exec & event hub server\n  hctl skill [show|install]          Print or install the agent SKILL.md\n  hctl completion <bash|zsh|fish>\n\nServices:\n")
	rows := make([][]string, 0, len(items))
	for _, it := range items {
		st := "not configured"
		if it.Configured {
			st = "ready"
		}
		rows = append(rows, []string{it.Service, st, it.Desc})
	}
	output.Table(os.Stdout, []string{"SERVICE", "STATUS", "DESCRIPTION"}, rows)
}

func handleComplete(args []string) {
	prefix := ""
	if len(args) > 0 {
		prefix = args[len(args)-1]
	}
	if len(args) <= 1 {
		cands := []complete.Candidate{
			{Value: "inventory", Desc: "Full house discovery (rooms, devices & commands)"},
			{Value: "discover", Desc: "Alias for inventory"},
			{Value: "status", Desc: "Show configured services"},
			{Value: "routines", Desc: "List, run, save, or capture deterministic routines"},
			{Value: "rules", Desc: "Manage event, sun, and scheduled automation rules"},
			{Value: "doctor", Desc: "Check hub reachability, caches, and services"},
			{Value: "connect", Desc: "Connect to a remote Tailscale hctl hub"},
			{Value: "use", Desc: "Switch active house (or local)"},
			{Value: "houses", Desc: "List configured houses"},
			{Value: "notify", Desc: "Stream live hub events to desktop notifications"},
			{Value: "audit", Desc: "View audit log of executed commands"},
			{Value: "serve", Desc: "Run Tailscale remote exec & event hub server"},
			{Value: "skill", Desc: "Print or install the agent SKILL.md"},
			{Value: "completion", Desc: "Generate bash/zsh/fish completion"},
		}
		for _, s := range services {
			cands = append(cands, complete.Candidate{Value: s.name, Desc: s.desc})
		}
		complete.Print(os.Stdout, prefix, cands)
		return
	}
	switch args[0] {
	case "use":
		if len(args) == 2 {
			remote.CompleteUse(prefix)
		}
		return
	case "routines", "routine":
		completeRoutines(args[1:], prefix)
		return
	case "serve":
		if len(args) == 2 {
			complete.Print(os.Stdout, prefix, []complete.Candidate{
				{Value: "setup", Desc: "Configure house name & listen address"},
				{Value: "token", Desc: "Print Tailscale URL and auth token"},
				{Value: "clients", Desc: "Manage per-device Bearer tokens (list/add/revoke)"},
			})
		}
		return
	case "skill":
		if len(args) == 2 {
			complete.Print(os.Stdout, prefix, []complete.Candidate{
				{Value: "install", Desc: "Install SKILL.md into ~/.agents/skills/hctl/"},
				{Value: "show", Desc: "Print SKILL.md to stdout"},
			})
		}
		return
	case "version", "--version", "-v":
		_, asJSON := output.ExtractJSONFlag(args[1:])
		if asJSON {
			_ = output.PrintJSON(os.Stdout, map[string]string{"version": version, "commit": commit})
		} else {
			fmt.Printf("hctl %s (%s)\n", version, commit)
		}
		return
	case "completion":
		if len(args) == 2 {
			complete.Print(os.Stdout, prefix, []complete.Candidate{
				{Value: "bash"}, {Value: "zsh"}, {Value: "fish"},
			})
		}
		return
	}
	if svc := findService(args[0]); svc != nil {
		svc.complete(args[1:])
	}
}

func runSkill(args []string) error {
	args, asJSON := output.ExtractJSONFlag(args)
	sub := "show"
	if len(args) > 0 {
		sub = args[0]
		args = args[1:]
	}
	switch sub {
	case "show", "print":
		if asJSON {
			return output.PrintJSON(os.Stdout, map[string]string{"skill": hctl.SkillMarkdown})
		}
		fmt.Print(hctl.SkillMarkdown)
		return nil
	case "install":
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		customDir := false
		dir := filepath.Join(home, ".agents", "skills", "hctl")
		for i := 0; i < len(args); i++ {
			if (args[i] == "--dir" || args[i] == "-d") && i+1 < len(args) {
				dir = args[i+1]
				customDir = true
				i++
			}
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		dest := filepath.Join(dir, "SKILL.md")
		if err := os.WriteFile(dest, []byte(hctl.SkillMarkdown), 0o644); err != nil {
			return err
		}
		var linked []string
		if !customDir {
			for _, parent := range []string{
				filepath.Join(home, ".claude", "skills"),
				filepath.Join(home, ".codex", "skills"),
				filepath.Join(home, ".gemini", "config", "skills"),
			} {
				if st, err := os.Stat(parent); err == nil && st.IsDir() {
					linkPath := filepath.Join(parent, "hctl")
					_ = os.Remove(linkPath)
					if os.Symlink(dir, linkPath) == nil {
						linked = append(linked, linkPath)
					}
				}
			}
		}
		if asJSON {
			return output.PrintJSON(os.Stdout, map[string]any{"installed": dest, "linked": linked})
		}
		fmt.Printf("Installed hctl skill -> %s\n", dest)
		for _, l := range linked {
			fmt.Printf("  linked -> %s\n", l)
		}
		return nil
	default:
		return fmt.Errorf("usage: hctl skill [show|install [--dir <path>]]")
	}
}
