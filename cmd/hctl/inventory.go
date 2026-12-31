package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"

	"github.com/dhh/hctl/internal/adt"
	"github.com/dhh/hctl/internal/atv"
	"github.com/dhh/hctl/internal/august"
	"github.com/dhh/hctl/internal/avr"
	"github.com/dhh/hctl/internal/awair"
	"github.com/dhh/hctl/internal/c4"
	"github.com/dhh/hctl/internal/config"
	"github.com/dhh/hctl/internal/ha"
	"github.com/dhh/hctl/internal/kef"
	"github.com/dhh/hctl/internal/lgtv"
	"github.com/dhh/hctl/internal/lutron"
	"github.com/dhh/hctl/internal/messana"
	"github.com/dhh/hctl/internal/nest"
	"github.com/dhh/hctl/internal/output"
	"github.com/dhh/hctl/internal/player"
	"github.com/dhh/hctl/internal/pool"
	"github.com/dhh/hctl/internal/ring"
	"github.com/dhh/hctl/internal/unifi"
	"github.com/dhh/hctl/internal/wiim"
)

type HouseInventory struct {
	Lutron     LutronInventory   `json:"lutron"`
	Pool       PoolInventory     `json:"pool"`
	WiiM       WiiMInventory     `json:"wiim"`
	Messana    MessanaInventory  `json:"messana"`
	August     AugustInventory   `json:"august"`
	Ring       RingInventory     `json:"ring"`
	Nest       NestInventory     `json:"nest"`
	C4         C4Inventory       `json:"c4"`
	LGTV       LGTVInventory     `json:"lgtv"`
	ATV        ATVInventory      `json:"atv"`
	ADT        ADTInventory      `json:"adt"`
	UniFi      UniFiInventory    `json:"unifi"`
	HA         HAInventory       `json:"ha"`
	Awair      AwairInventory    `json:"awair"`
	KEF        KEFInventory      `json:"kef"`
	AVR        AVRInventory      `json:"avr"`
	Roku       player.Inventory  `json:"roku"`
	Sonos      player.Inventory  `json:"sonos"`
	HEOS       player.Inventory  `json:"heos"`
	SyncErrors map[string]string `json:"sync_errors,omitempty"`
}

type LutronRoomSummary struct {
	Slug   string   `json:"slug"`
	Path   string   `json:"path"`
	Lights []string `json:"lights,omitempty"`
	Shades []string `json:"shades,omitempty"`
}

type LutronKeypadSummary struct {
	Slug    string   `json:"slug"`
	Buttons []string `json:"buttons,omitempty"`
}

type LutronInventory struct {
	Configured bool                  `json:"configured"`
	Cached     bool                  `json:"cached"`
	Project    string                `json:"project,omitempty"`
	Commands   []string              `json:"commands"`
	DoorsGates []string              `json:"doors_and_gates,omitempty"`
	Rooms      []LutronRoomSummary   `json:"rooms,omitempty"`
	KeypadList []LutronKeypadSummary `json:"keypads,omitempty"`
	Keypads    int                   `json:"keypad_count,omitempty"`
}

type PoolInventory struct {
	Configured bool     `json:"configured"`
	Cached     bool     `json:"cached"`
	Commands   []string `json:"commands"`
	Lights     []string `json:"lights,omitempty"`
	Scenes     []string `json:"scenes,omitempty"`
	Auxes      []string `json:"auxes,omitempty"`
}

type WiiMInventory struct {
	Configured bool           `json:"configured"`
	Cached     bool           `json:"cached"`
	Commands   []string       `json:"commands"`
	Speakers   []wiim.Speaker `json:"speakers,omitempty"`
}

type MessanaInventory struct {
	Configured bool                `json:"configured"`
	Cached     bool                `json:"cached"`
	Commands   []string            `json:"commands"`
	Zones      []messana.Zone      `json:"zones,omitempty"`
	Schedules  []messana.Schedule  `json:"schedules,omitempty"`
	Macrozones []messana.Macrozone `json:"macrozones,omitempty"`
	Groups     []messana.Group     `json:"groups,omitempty"`
}

type AugustInventory struct {
	Configured bool              `json:"configured"`
	Cached     bool              `json:"cached"`
	Commands   []string          `json:"commands"`
	Locks      []august.LockInfo `json:"locks,omitempty"`
}

type RingInventory struct {
	Configured bool            `json:"configured"`
	Cached     bool            `json:"cached"`
	Commands   []string        `json:"commands"`
	Devices    []ring.Device   `json:"devices,omitempty"`
	Locations  []ring.Location `json:"locations,omitempty"`
}

type NestInventory struct {
	Configured bool          `json:"configured"`
	Cached     bool          `json:"cached"`
	Commands   []string      `json:"commands"`
	Devices    []nest.Device `json:"devices,omitempty"`
}

type C4Inventory struct {
	Configured bool      `json:"configured"`
	Cached     bool      `json:"cached"`
	Commands   []string  `json:"commands"`
	Rooms      []c4.Item `json:"rooms,omitempty"`
	Items      []c4.Item `json:"items,omitempty"`
}

type LGTVInventory struct {
	Configured bool            `json:"configured"`
	Cached     bool            `json:"cached"`
	Commands   []string        `json:"commands"`
	TVs        []lgtv.PublicTV `json:"tvs,omitempty"`
}

type ATVInventory struct {
	Configured bool               `json:"configured"`
	Cached     bool               `json:"cached"`
	Commands   []string           `json:"commands"`
	Devices    []atv.PublicDevice `json:"devices,omitempty"`
}

type ADTInventory struct {
	Configured bool       `json:"configured"`
	Cached     bool       `json:"cached"`
	SiteName   string     `json:"site_name,omitempty"`
	Alarm      string     `json:"alarm,omitempty"`
	Commands   []string   `json:"commands"`
	Zones      []adt.Zone `json:"zones,omitempty"`
}

type UniFiInventory struct {
	Configured bool                  `json:"configured"`
	Cached     bool                  `json:"cached"`
	SiteName   string                `json:"site_name,omitempty"`
	Commands   []string              `json:"commands"`
	Devices    []unifi.Device        `json:"devices,omitempty"`
	Networks   []unifi.Network       `json:"networks,omitempty"`
	WiFi       []unifi.WiFiBroadcast `json:"wifi,omitempty"`
}

type HAInventory struct {
	Configured bool        `json:"configured"`
	Cached     bool        `json:"cached"`
	Commands   []string    `json:"commands"`
	Entities   []ha.Entity `json:"entities,omitempty"`
}

type AwairInventory struct {
	Configured bool            `json:"configured"`
	Cached     bool            `json:"cached"`
	Commands   []string        `json:"commands"`
	Monitors   []awair.Monitor `json:"monitors,omitempty"`
}

type KEFInventory struct {
	Configured bool          `json:"configured"`
	Cached     bool          `json:"cached"`
	Commands   []string      `json:"commands"`
	Speakers   []kef.Speaker `json:"speakers,omitempty"`
}

type AVRInventory struct {
	Configured bool           `json:"configured"`
	Cached     bool           `json:"cached"`
	Commands   []string       `json:"commands"`
	Receivers  []avr.Receiver `json:"receivers,omitempty"`
}

func runInventory(ctx context.Context, args []string) error {
	args, asJSON := output.ExtractJSONFlag(args)
	syncAll := false
	for _, a := range args {
		if a == "--sync" || a == "-s" {
			syncAll = true
		}
	}

	var syncErrors map[string]string
	if syncAll {
		syncErrors = map[string]string{}
		var mu sync.Mutex
		recordErr := func(name string, err error) {
			if err == nil {
				return
			}
			mu.Lock()
			syncErrors[name] = err.Error()
			mu.Unlock()
			fmt.Fprintf(os.Stderr, "%s sync: %v\n", name, err)
		}
		var wg sync.WaitGroup
		run := func(name string, fn func() error) {
			wg.Add(1)
			go func() {
				defer wg.Done()
				recordErr(name, fn())
			}()
		}
		run("wiim", func() error { _, err := wiim.Discover(ctx); return err })
		run("lgtv", func() error { _, err := lgtv.Discover(ctx); return err })
		run("atv", func() error { _, err := atv.Discover(ctx); return err })
		if lutron.IsConfigured() {
			run("lutron", func() error {
				cfg, err := lutron.LoadConfig()
				if err != nil {
					return err
				}
				_, err = lutron.FetchDB(ctx, cfg.Host)
				return err
			})
		}
		if pool.IsConfigured() {
			run("pool", func() error { return pool.Sync(ctx) })
		}
		if messana.IsConfigured() {
			run("messana", func() error { return messana.Sync(ctx) })
		}
		if august.IsConfigured() {
			run("august", func() error { return august.Sync(ctx) })
		}
		if ring.IsConfigured() {
			run("ring", func() error { return ring.Sync(ctx) })
		}
		if nest.IsConfigured() {
			run("nest", func() error { return nest.Sync(ctx) })
		}
		if c4.IsConfigured() {
			run("c4", func() error { return c4.Sync(ctx) })
		}
		if adt.IsConfigured() {
			run("adt", func() error { return adt.Sync(ctx) })
		}
		if unifi.IsConfigured() {
			run("unifi", func() error { return unifi.Sync(ctx) })
		}
		if ha.IsConfigured() {
			run("ha", func() error { return ha.Sync(ctx) })
		}
		if awair.IsConfigured() || unifi.IsConfigured() {
			run("awair", func() error { _, err := awair.Sync(ctx); return err })
		}
		run("kef", func() error { _, err := kef.Discover(ctx); return err })
		wg.Wait()
	}

	inv := buildInventory()
	if len(syncErrors) > 0 {
		inv.SyncErrors = syncErrors
	}
	if asJSON {
		return output.PrintJSON(os.Stdout, inv)
	}
	printInventoryHuman(inv)
	return nil
}

func buildInventory() HouseInventory {
	inv := HouseInventory{
		Lutron: LutronInventory{
			Configured: lutron.IsConfigured(),
			Commands: []string{
				"hctl lutron light <on|off|set|dim|brighten> <room-or-slug> [amount] [--fade sec]",
				"hctl lutron shade <open|close|stop|set|raise|lower> <room-or-slug> [amount]",
				"hctl lutron cco <trigger|on|off> <door-or-gate-slug>",
				"hctl lutron lights|shades|ccos [room] [--live] [--json]",
				"hctl lutron press <keypad-slug> <button>",
			},
		},
		Pool: PoolInventory{
			Configured: pool.IsConfigured(),
			Commands: []string{
				"hctl pool status [--json]",
				"hctl pool light <on|off|toggle> [slug]",
				"hctl pool pump <pool|spa> <on|off|toggle>",
				"hctl pool heater <pool|spa> <on|off|toggle>",
				"hctl pool temp <pool|spa> <deg|+N|-N>",
				"hctl pool aux <slug> <on|off|toggle>",
				"hctl pool scene <slug>",
			},
		},
		WiiM: WiiMInventory{
			Configured: wiim.IsConfigured(),
			Commands: []string{
				"hctl wiim list [--live] [--json]",
				"hctl wiim status <speaker> [--json]",
				"hctl wiim vol <speaker|all> <0-100|+N|-N>",
				"hctl wiim play|pause|toggle|stop|next|prev|mute|unmute <speaker|all>",
				"hctl wiim preset <speaker> <1-12>",
				"hctl wiim group <leader> <follower...> | hctl wiim groups | hctl wiim ungroup <speaker...>",
			},
		},
		Messana: MessanaInventory{
			Configured: messana.IsConfigured(),
			Commands: []string{
				"hctl messana status [--json]",
				"hctl messana set <zone|all> <temp|+N|-N> [--heat|--cool] [--keep-schedule]",
				"hctl messana on|off <zone|all|system>",
				"hctl messana schedule list|on|off|assign <zone|all> [schedule]",
				"hctl messana macrozone list|set|schedule <macrozone> ...",
				"hctl messana groups | hctl messana season <group|all> <heat|cool|auto>",
				"hctl messana energy-save|hrv <on|off> <zone|all>",
				"hctl messana equipment [--json]",
			},
		},
		August: AugustInventory{
			Configured: august.IsConfigured(),
			Commands: []string{
				"hctl august status [lock] [--live] [--json]",
				"hctl august lock|unlock|unlatch [lock]",
				"hctl august activity [lock] [--limit 10]",
			},
		},
		Ring: RingInventory{
			Configured: ring.IsConfigured(),
			Commands: []string{
				"hctl ring status [device] [--live] [--json]",
				"hctl ring snapshot <device> [-o file.jpg]",
				"hctl ring light|siren <on|off> <device>",
				"hctl ring open <intercom>",
				"hctl ring mode [location] [disarmed|home|away]",
				"hctl ring history <device> [--limit 10]",
			},
		},
		Nest: NestInventory{
			Configured: nest.IsConfigured(),
			Commands: []string{
				"hctl nest list [--json] | hctl nest sync [--json]",
				"hctl nest status [device] [--json]",
				"hctl nest snapshot <device> [-o file.jpg]",
				"hctl nest watch [--json]",
			},
		},
		C4: C4Inventory{
			Configured: c4.IsConfigured(),
			Commands: []string{
				"hctl c4 rooms [--json] | hctl c4 devices [room|category] [--json]",
				"hctl c4 status <room|device> [--json]",
				"hctl c4 room <room> <off|play|pause|stop|mute|unmute|vol|source> [val]",
				"hctl c4 commands <room|device> | hctl c4 cmd <room|device> <CMD> [k=v ...]",
			},
		},
		LGTV: LGTVInventory{
			Configured: lgtv.IsConfigured(),
			Commands: []string{
				"hctl lgtv status|on|off|mute|unmute|play|pause [tv]",
				"hctl lgtv vol [tv] <0-100|+N|-N>",
				"hctl lgtv input [tv] <hdmi1..4> | hctl lgtv app [tv] <name>",
				"hctl lgtv toast [tv] <message>",
			},
		},
		ATV: ATVInventory{
			Configured: atv.IsConfigured(),
			Commands: []string{
				"hctl atv status|on|off|play|pause|toggle|home|menu|select <tv>",
				"hctl atv apps <tv> | hctl atv app <tv> <name>",
			},
		},
		ADT: ADTInventory{
			Configured: adt.IsConfigured(),
			Commands: []string{
				"hctl adt status [--json]",
				"hctl adt zones [--open] [--json]",
				"hctl adt arm <stay|away|night> [--force] [--json]",
				"hctl adt disarm [--json]",
				"hctl adt history [--hours 24] [--limit 20]",
			},
		},
		UniFi: UniFiInventory{
			Configured: unifi.IsConfigured(),
			Commands: []string{
				"hctl unifi status [--json]",
				"hctl unifi devices [device] [--json]",
				"hctl unifi clients [query] [--wired|--wifi] [--json]",
				"hctl unifi networks [--json]",
				"hctl unifi wifi [list|on|off <ssid>] [--json]",
				"hctl unifi restart <device>",
				"hctl unifi poe cycle <switch> <port>",
			},
		},
	}

	if top, err := lutron.LoadCachedTopology(); err == nil {
		inv.Lutron.Cached = true
		inv.Lutron.Project = top.Project
		inv.Lutron.Keypads = len(top.Keypads)

		byRoom := make(map[string]*LutronRoomSummary)
		var roomOrder []string
		for _, r := range top.Rooms {
			key := r.Path
			byRoom[key] = &LutronRoomSummary{Slug: r.Slug, Path: r.Path}
			roomOrder = append(roomOrder, key)
		}
		for _, o := range top.Outputs {
			switch o.Kind {
			case "cco":
				inv.Lutron.DoorsGates = append(inv.Lutron.DoorsGates, o.Slug)
			case "shade":
				if rs := byRoom[o.RoomPath]; rs != nil {
					rs.Shades = append(rs.Shades, o.Slug)
				}
			default:
				if rs := byRoom[o.RoomPath]; rs != nil {
					rs.Lights = append(rs.Lights, o.Slug)
				}
			}
		}
		for _, k := range roomOrder {
			rs := byRoom[k]
			if len(rs.Lights) > 0 || len(rs.Shades) > 0 {
				inv.Lutron.Rooms = append(inv.Lutron.Rooms, *rs)
			}
		}
		for _, kp := range top.Keypads {
			if len(kp.Buttons) == 0 {
				continue
			}
			var btns []string
			for _, b := range kp.Buttons {
				btns = append(btns, fmt.Sprintf("%d:%s", b.Number, b.Name))
			}
			inv.Lutron.KeypadList = append(inv.Lutron.KeypadList, LutronKeypadSummary{Slug: kp.Slug, Buttons: btns})
		}
	}

	var poolDevs []pool.DeviceItem
	if config.LoadCacheJSON("pool-devices.json", &poolDevs) == nil && len(poolDevs) > 0 {
		inv.Pool.Cached = true
		for _, d := range poolDevs {
			if d.Hidden {
				continue
			}
			switch d.Kind {
			case "light":
				inv.Pool.Lights = append(inv.Pool.Lights, d.Slug)
			case "onetouch":
				inv.Pool.Scenes = append(inv.Pool.Scenes, d.Slug)
			case "aux":
				inv.Pool.Auxes = append(inv.Pool.Auxes, d.Slug)
			}
		}
	}

	var speakers []wiim.Speaker
	if config.LoadCacheJSON("wiim-devices.json", &speakers) == nil && len(speakers) > 0 {
		inv.WiiM.Cached = true
		inv.WiiM.Speakers = speakers
	}

	if mc, err := messana.LoadCache(); err == nil && len(mc.Zones) > 0 {
		inv.Messana.Cached = true
		inv.Messana.Zones = mc.Zones
		inv.Messana.Schedules = mc.Schedules
		inv.Messana.Macrozones = mc.Macrozones
		inv.Messana.Groups = mc.Groups
	}

	var locks []august.LockInfo
	if config.LoadCacheJSON("august-locks.json", &locks) == nil && len(locks) > 0 {
		inv.August.Cached = true
		inv.August.Locks = locks
	}

	if rc, err := ring.LoadCache(); err == nil && (len(rc.Devices) > 0 || len(rc.Locations) > 0) {
		inv.Ring.Cached = true
		inv.Ring.Devices = rc.Devices
		inv.Ring.Locations = rc.Locations
	}

	if nc, err := nest.LoadCache(); err == nil && len(nc.Devices) > 0 {
		inv.Nest.Cached = true
		inv.Nest.Devices = nc.Devices
	}

	if cc, err := c4.LoadCache(); err == nil && (len(cc.Rooms) > 0 || len(cc.Items) > 0) {
		inv.C4.Cached = true
		inv.C4.Rooms = cc.Rooms
		inv.C4.Items = cc.Items
	}

	var tvs []lgtv.TVConfig
	if config.LoadCacheJSON("lgtv-devices.json", &tvs) == nil && len(tvs) > 0 {
		inv.LGTV.Cached = true
		for _, t := range tvs {
			inv.LGTV.TVs = append(inv.LGTV.TVs, lgtv.PublicTV{Name: t.Name, Slug: t.Slug, IP: t.IP, MAC: t.MAC, Model: t.Model, Paired: t.ClientKey != ""})
		}
	}

	var atvs []atv.Device
	if config.LoadCacheJSON("atv-devices.json", &atvs) == nil && len(atvs) > 0 {
		inv.ATV.Cached = true
		for _, d := range atvs {
			inv.ATV.Devices = append(inv.ATV.Devices, atv.PublicDevice{Name: d.Name, Slug: d.Slug, IP: d.IP, Model: d.Model, Paired: d.Credentials != ""})
		}
	}

	if ac, err := adt.LoadCache(); err == nil && (ac.SiteName != "" || len(ac.Zones) > 0) {
		inv.ADT.Cached = true
		inv.ADT.SiteName = ac.SiteName
		inv.ADT.Alarm = ac.Alarm
		inv.ADT.Zones = ac.Zones
	}

	if uc, err := unifi.LoadCache(); err == nil && (uc.SiteName != "" || len(uc.Devices) > 0) {
		inv.UniFi.Cached = true
		inv.UniFi.SiteName = uc.SiteName
		inv.UniFi.Devices = uc.Devices
		inv.UniFi.Networks = uc.Networks
		inv.UniFi.WiFi = uc.WiFi
	}

	inv.HA = HAInventory{
		Configured: ha.IsConfigured(),
		Commands: []string{
			"hctl ha status [domain|entity_id] [--json]",
			"hctl ha health [domain] [--json]",
			"hctl ha diagnose [--json]",
			"hctl ha schedules [--json]",
			"hctl ha apply light.id=35% switch.id=off [--json]",
			"hctl garage status | hctl garage open|close cover.id --confirm",
			"hctl locks status | hctl locks lock|unlock lock.id --confirm",
			"hctl ha verify <entity_id=state> ... [--json]",
			"hctl ha on|off <entity_id> [--json]",
			"hctl ha run <script.id|scene.id> [--json]",
		},
	}
	if entities, err := ha.LoadCache(); err == nil {
		inv.HA.Cached = true
		inv.HA.Entities = entities
	}

	inv.Awair = AwairInventory{
		Configured: awair.IsConfigured(),
		Commands: []string{
			"hctl awair status [monitor] [--json]",
			"hctl awair sync | hctl awair add <name> <ip> [--room <room>]",
		},
	}
	if mons, err := awair.LoadMonitors(); err == nil && len(mons) > 0 {
		inv.Awair.Cached = true
		inv.Awair.Monitors = mons
	}

	inv.KEF = KEFInventory{
		Configured: kef.IsConfigured(),
		Commands: []string{
			"hctl kef status [speaker] [--json]",
			"hctl kef on|off|mute|unmute|toggle|next|prev [speaker]",
			"hctl kef vol [speaker] <0-100|+N|-N> | hctl kef source [speaker] <usb|wifi|bluetooth|tv|optical|coaxial|analog>",
		},
	}
	if sps, err := kef.LoadSpeakers(); err == nil && len(sps) > 0 {
		inv.KEF.Cached = true
		inv.KEF.Speakers = sps
	}

	inv.AVR = AVRInventory{
		Configured: avr.IsConfigured(),
		Commands: []string{
			"hctl avr status [avr] [--json]",
			"hctl avr on|off|mute|unmute [avr]",
			"hctl avr vol [avr] <0-100|+N|-N> | hctl avr source [avr] <input>",
		},
	}
	if recs, err := avr.LoadReceivers(); err == nil && len(recs) > 0 {
		inv.AVR.Cached = true
		inv.AVR.Receivers = recs
	}

	inv.Roku = player.Roku.Inventory()
	inv.Sonos = player.Sonos.Inventory()
	inv.HEOS = player.HEOS.Inventory()
	return inv
}

func printInventoryHuman(inv HouseInventory) {
	statusTag := func(configured, cached bool) string {
		switch {
		case configured && cached:
			return "ready"
		case configured:
			return "configured (not cached yet)"
		case cached:
			return "cached (needs login for writes)"
		default:
			return "not configured"
		}
	}

	fmt.Printf("LUTRON [%s]\n", statusTag(inv.Lutron.Configured, inv.Lutron.Cached))
	if inv.Lutron.Cached {
		lights, shades := 0, 0
		for _, r := range inv.Lutron.Rooms {
			lights += len(r.Lights)
			shades += len(r.Shades)
		}
		fmt.Printf("  Project: %s | %d rooms, %d lights, %d shades, %d doors/gates, %d keypads\n",
			inv.Lutron.Project, len(inv.Lutron.Rooms), lights, shades, len(inv.Lutron.DoorsGates), inv.Lutron.Keypads)
		if len(inv.Lutron.DoorsGates) > 0 {
			fmt.Printf("  Doors/Gates: %s\n", strings.Join(inv.Lutron.DoorsGates, ", "))
		}
	}

	fmt.Printf("\nPOOL [%s]\n", statusTag(inv.Pool.Configured, inv.Pool.Cached))
	if inv.Pool.Cached {
		fmt.Printf("  Lights: %s | Scenes: %s | Auxes: %s\n",
			strings.Join(inv.Pool.Lights, ", "),
			strings.Join(inv.Pool.Scenes, ", "),
			strings.Join(inv.Pool.Auxes, ", "))
	}

	fmt.Printf("\nWIIM [%s]\n", statusTag(inv.WiiM.Configured, inv.WiiM.Cached))
	if inv.WiiM.Cached {
		var slugs []string
		for _, s := range inv.WiiM.Speakers {
			slugs = append(slugs, s.Slug)
		}
		fmt.Printf("  %d speakers: %s\n", len(slugs), strings.Join(slugs, ", "))
	}

	fmt.Printf("\nMESSANA [%s]\n", statusTag(inv.Messana.Configured, inv.Messana.Cached))
	if inv.Messana.Cached {
		var zslugs, sslugs, mslugs []string
		for _, z := range inv.Messana.Zones {
			zslugs = append(zslugs, z.Slug)
		}
		for _, s := range inv.Messana.Schedules {
			sslugs = append(sslugs, s.Slug)
		}
		for _, m := range inv.Messana.Macrozones {
			mslugs = append(mslugs, m.Slug)
		}
		fmt.Printf("  %d zones: %s\n", len(zslugs), strings.Join(zslugs, ", "))
		if len(sslugs) > 0 {
			fmt.Printf("  %d schedules: %s\n", len(sslugs), strings.Join(sslugs, ", "))
		}
		if len(mslugs) > 0 {
			fmt.Printf("  %d macrozones: %s\n", len(mslugs), strings.Join(mslugs, ", "))
		}
	}

	fmt.Printf("\nAUGUST [%s]\n", statusTag(inv.August.Configured, inv.August.Cached))
	if inv.August.Cached {
		var slugs []string
		for _, l := range inv.August.Locks {
			slugs = append(slugs, l.Slug)
		}
		fmt.Printf("  %d locks: %s\n", len(slugs), strings.Join(slugs, ", "))
	}

	fmt.Printf("\nRING [%s]\n", statusTag(inv.Ring.Configured, inv.Ring.Cached))
	if inv.Ring.Cached {
		var slugs []string
		for _, d := range inv.Ring.Devices {
			slugs = append(slugs, fmt.Sprintf("%s (%s)", d.Slug, d.Category))
		}
		fmt.Printf("  %d devices: %s\n", len(slugs), strings.Join(slugs, ", "))
	}

	fmt.Printf("\nNEST [%s]\n", statusTag(inv.Nest.Configured, inv.Nest.Cached))
	if inv.Nest.Cached {
		var slugs []string
		for _, d := range inv.Nest.Devices {
			slugs = append(slugs, fmt.Sprintf("%s (%s)", d.Slug, d.Category))
		}
		fmt.Printf("  %d devices: %s\n", len(slugs), strings.Join(slugs, ", "))
	}

	fmt.Printf("\nC4 [%s]\n", statusTag(inv.C4.Configured, inv.C4.Cached))
	if inv.C4.Cached {
		var rslugs []string
		for _, r := range inv.C4.Rooms {
			rslugs = append(rslugs, r.Slug)
		}
		fmt.Printf("  %d rooms (%s), %d devices\n", len(inv.C4.Rooms), strings.Join(rslugs, ", "), len(inv.C4.Items))
	}

	fmt.Printf("\nLGTV [%s]\n", statusTag(inv.LGTV.Configured, inv.LGTV.Cached))
	if inv.LGTV.Cached {
		var slugs []string
		for _, t := range inv.LGTV.TVs {
			slugs = append(slugs, fmt.Sprintf("%s (%s)", t.Slug, t.IP))
		}
		fmt.Printf("  %d TVs: %s\n", len(slugs), strings.Join(slugs, ", "))
	}

	fmt.Printf("\nATV [%s]\n", statusTag(inv.ATV.Configured, inv.ATV.Cached))
	if inv.ATV.Cached {
		var slugs []string
		for _, d := range inv.ATV.Devices {
			slugs = append(slugs, fmt.Sprintf("%s (%s)", d.Slug, d.IP))
		}
		fmt.Printf("  %d Apple TVs: %s\n", len(slugs), strings.Join(slugs, ", "))
	}

	fmt.Printf("\nADT [%s]\n", statusTag(inv.ADT.Configured, inv.ADT.Cached))
	if inv.ADT.Cached {
		fmt.Printf("  Site: %s | Last Alarm: %s | %d zones\n", inv.ADT.SiteName, inv.ADT.Alarm, len(inv.ADT.Zones))
	}

	fmt.Printf("\nUNIFI [%s]\n", statusTag(inv.UniFi.Configured, inv.UniFi.Cached))
	if inv.UniFi.Cached {
		fmt.Printf("  Site: %s | %d devices, %d networks, %d Wi-Fi SSIDs\n",
			inv.UniFi.SiteName, len(inv.UniFi.Devices), len(inv.UniFi.Networks), len(inv.UniFi.WiFi))
	}

	fmt.Printf("\nHOME ASSISTANT [%s]\n", statusTag(inv.HA.Configured, inv.HA.Cached))
	if inv.HA.Cached {
		fmt.Printf("  %d entities (hctl ha status)\n", len(inv.HA.Entities))
	}

	fmt.Printf("\nAWAIR [%s]\n", statusTag(inv.Awair.Configured, inv.Awair.Cached))
	if inv.Awair.Cached {
		var names []string
		for _, m := range inv.Awair.Monitors {
			names = append(names, fmt.Sprintf("%s (%s)", m.Slug, m.IP))
		}
		fmt.Printf("  %d monitors: %s\n", len(names), strings.Join(names, ", "))
	}

	fmt.Printf("\nKEF [%s]\n", statusTag(inv.KEF.Configured, inv.KEF.Cached))
	if inv.KEF.Cached {
		var names []string
		for _, s := range inv.KEF.Speakers {
			names = append(names, fmt.Sprintf("%s (%s)", s.Slug, s.IP))
		}
		fmt.Printf("  %d speakers: %s\n", len(names), strings.Join(names, ", "))
	}

	fmt.Printf("\nAVR [%s]\n", statusTag(inv.AVR.Configured, inv.AVR.Cached))
	if inv.AVR.Cached {
		var names []string
		for _, r := range inv.AVR.Receivers {
			names = append(names, fmt.Sprintf("%s (%s %s @ %s)", r.Slug, r.Brand, r.Model, r.IP))
		}
		fmt.Printf("  %d receivers: %s\n", len(names), strings.Join(names, ", "))
	}

	for _, group := range []struct {
		name      string
		inventory player.Inventory
	}{
		{"ROKU", inv.Roku}, {"SONOS", inv.Sonos}, {"HEOS", inv.HEOS},
	} {
		if !group.inventory.Configured {
			continue
		}
		fmt.Printf("\n%s [ready]\n", group.name)
		for _, d := range group.inventory.Devices {
			fmt.Printf("  %s (%s)\n", d.Slug, d.IP)
		}
	}

	fmt.Println("\nTip: run 'hctl inventory --json' for full agent-ready device slugs and command syntax.")
}
