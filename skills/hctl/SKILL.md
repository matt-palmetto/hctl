---
name: hctl
description: |
  Control and inspect the user's smart home via the `hctl` CLI: Lutron lights,
  shades/blinds, and doors/gates; Messana HVAC zones, temperatures, and schedules;
  Jandy iAquaLink pool and spa/jacuzzi; WiiM multiroom speakers; August smart locks;
  Ring doorbells, cameras, snapshots, gate controllers, and modes; Google Home / Nest
  cameras and events; Ubiquiti UniFi Network switches, APs, Wi-Fi, PoE, and clients;
  Home Assistant entities, scripts and scenes; Control4 AV rooms and automation; LG webOS TVs; Apple TVs; and ADT Pulse security
  alarm & sensors. Use for ANY home automation, room, device, network, or house status request.
triggers:
  - hctl
  - home assistant
  - lights
  - light
  - dim
  - brighten
  - shades
  - blinds
  - thermostat
  - temperature
  - hvac
  - messana
  - pool
  - spa
  - jacuzzi
  - speaker
  - speakers
  - wiim
  - lock
  - unlock
  - august
  - ring
  - nest
  - google home
  - unifi
  - ubiquiti
  - wifi
  - network
  - dhcp
  - poe
  - doorbell
  - camera
  - snapshot
  - gate
  - garage
  - lutron
  - control4
  - c4
  - apple tv
  - lg tv
  - adt
  - alarm
  - security
  - arm
  - disarm
---

# hctl — Smart Home Control

`hctl` is a unified single-binary smart-home CLI gateway installed on `$PATH`. Never guess room names, device slugs, or subcommands — discover them live from `hctl`.

## Workflow

1. **Discover the house first:**
   ```bash
   hctl inventory --json
   ```
   This returns every configured service (`lutron`, `pool`, `wiim`, `messana`, `august`, `ring`, `nest`, `unifi`, `ha`, `c4`, `lgtv`, `atv`, `adt`), all cached room/device/schedule slugs, and exact command syntax.
   - If a device or service was recently added, refresh caches with `hctl inventory --sync --json`.
   - For detailed syntax of any service, run `hctl <service> help`.
   - Run `hctl doctor` to verify hub reachability, caches, and services.

2. **Check live state when needed:**
   Add `--live` / `--json` to status or list commands (e.g., `hctl lutron lights office --live`, `hctl messana status --json`, `hctl pool status --json`, `hctl wiim groups`).

3. **Execute actions cleanly:**
   Run one or more `hctl <service> ...` commands matching the user's request, then report the exact state changes concisely.

## Service Notes

- **Garage doors and locks:** Read `hctl garage status --json` or `hctl locks status --json`. Only act on an explicit request for one exact device. Resolve ambiguous names with the user. Confirm the area is clear before moving a door. Use `hctl garage open|close cover.id --confirm` or `hctl locks lock|unlock lock.id --confirm`, then recheck state. Never replay on timeout.
- **Scenes and schedules:** Use `hctl ha schedules --json` for Home Assistant triggers and `hctl rules list --json` for hub rules. Check both before scheduling. A dashboard schedule copies the levels at creation. A rule with `--routine` follows later edits. `hctl ha apply light.desk=35% switch.lamp=off` sends one request for authorized lights and switches. Verify the resulting states separately.
- **Home Assistant:** `hctl ha status [domain|entity_id] --json` reads live states. `hctl ha health --json` lists unavailable, unknown and missing control targets. Use `hctl ha diagnose --json` to group failures by integration. Use only exact IDs with the requested action in `ha.entities[].actions` from inventory. Use `ha on|off <entity_id>` for lights, switches and fans or `ha run <entity_id>` for scripts and scenes. Confirm physical-entry intent before any indirect action. Acceptance does not establish completion. Check effects with `hctl ha verify light.desk=off media_player.tv=on --json` and report mismatches without replaying the action.
- **Lutron:** Lights and shades accept room slugs or `room/device` slugs (e.g. `office/ceiling`). Contact closures (`hctl lutron ccos`) control physical doors/gates like `garage-door` and `car-gate` via `hctl lutron cco trigger <exact-slug>` (generic `lutron set` excludes CCOs and `cco trigger` rejects ambiguous targets).
- **Messana:** `hctl messana set <zone|all> <temp|+N|-N> [--heat|--cool]` automatically pauses an active schedule so the override sticks (pass `--keep-schedule` to leave the schedule running). Analyze recorded temperature, duty cycle, and overshoot with `hctl messana history [zone,...] [--range 6h|24h|7d|30d] [--csv|--json]`.
- **Pool:** `hctl pool status|light|pump|heater|temp|aux|scene` refuses blind toggles when the controller is offline.
- **WiiM:** Multiroom groups (`hctl wiim group <leader> <follower...>`, `hctl wiim groups`) route Spotify Connect / AirPlay through the **leader** speaker name.
- **Ring:** `snapshot` and `history` target cameras/doorbells; `open` targets access controllers/intercoms; `chime` targets chimes; `mode` requires an explicit location when multiple Ring locations exist.
- **Google Home / Nest:** `hctl nest list`, `hctl nest snapshot <camera> [-o file.jpg]` (captures a live JPEG frame on demand — works remotely over Tailscale too), `hctl nest status <cam>`, and `hctl nest watch` (Pub/Sub events).
- **Ubiquiti UniFi:** `hctl unifi status`, `hctl unifi devices [device]`, `hctl unifi clients [query] [--wired|--wifi]`, `hctl unifi networks`, `hctl unifi wifi [list|on|off <ssid>]`, `hctl unifi restart <device>`, and `hctl unifi poe cycle <switch> <port>`.
- **Control4:** `hctl c4 rooms`, `hctl c4 devices`, `hctl c4 room <room> <off|vol|mute|source>`, and `hctl c4 cmd <item> <CMD> [k=v ...]`.
- **ADT Pulse:** `hctl adt status`, `hctl adt zones [--open]`, `hctl adt arm <stay|away|night> [--force]`, `hctl adt disarm`, and `hctl adt history`.
- **Deterministic routines & rules:** `hctl routines [list|run <name>|save <name> -- <cmd...> ; <cmd...>|capture <name> [--rooms r1,r2] [--shades]]` runs/captures multi-step scenes directly; `hctl rules [list|add|enable|disable|delete]` manages event (Lutron keypad, Ring, Nest), sunrise/sunset, and scheduled automations.
- **Multi-house hubs:** `hctl houses` lists configured Tailscale hubs; `hctl use <house|local>` switches the default house; pass `hctl --house <slug> ...` to target a specific house for one command without switching defaults.
- **Audit log:** Commands are logged with timestamp, user, host, verified source (`cli`/`remote:<client>`/`routine`), duration, and result — view via `hctl audit [--limit N] [--service <svc>]`.
- **Physical entry:** Only run `august unlock`, `lutron cco trigger <slug>`, `ring open`, `ring mode disarmed`, or `adt disarm` when the user explicitly asks to open/unlock/disarm.
