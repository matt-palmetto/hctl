# hctl

Single-binary, agent-friendly Go CLI and Tailscale house hub for smart-home control — with consistent `--json` output, setup-aware dynamic shell autocomplete, deterministic routines, desktop doorbell notifications, and full command auditing.

`hctl` is purely the device/hub utility; external agents and LLMs (Omavoice, Claude, Codex, Antigravity, etc.) drive it via the CLI and embedded `SKILL.md`.

## Services

| Command | Service |
|---|---|
| `hctl lutron` | Lutron HomeWorks QS / RadioRA 2 lights, shades, keypads & contact closures |
| `hctl pool` | Jandy iAquaLink pool & spa |
| `hctl wiim` | WiiM / Linkplay local speakers & multiroom audio |
| `hctl messana` | Messana mControl / mBox local radiant HVAC |
| `hctl august` | August / Yale Access smart locks |
| `hctl ring` | Ring cameras, doorbells, snapshots, intercoms & modes |
| `hctl nest` | Google Home / Nest cameras & devices (SDM) |
| `hctl c4` | Control4 Director local automation, AV rooms & devices |
| `hctl lgtv` | LG webOS TVs (SSAP WebSocket + Wake-on-LAN) |
| `hctl atv` | Apple TVs (Companion protocol via `pyatv`) |
| `hctl adt` | ADT Pulse security alarm & door/window/motion sensors |
| `hctl unifi` | Ubiquiti UniFi Network gateway, switches, APs & clients |
| `hctl garage` | Home Assistant garage covers, with live state checks |
| `hctl locks` | Home Assistant door locks, with live state checks |
| `hctl ha` | Home Assistant entity states, health, verification, lights, switches, fans, scenes & scripts |
| `hctl awair` | Awair air quality monitors (CO₂, VOC, PM2.5 via Local API) |
| `hctl kef` | KEF W2 local speakers (LSX II, LS50W II, LS60) |
| `hctl avr` | Integra / Onkyo AV receivers (local eISCP) |
| `hctl roku` | Roku streaming players and TVs (local ECP) |
| `hctl sonos` | Sonos speakers (local UPnP) |
| `hctl heos` | Denon and Marantz players (local HEOS CLI) |

`hctl <name>` also delegates to any `hctl-<name>` plugin executable on `$PATH` (local CLI only; remote `/api/exec` enforces a strict allowlist).

## Build & Install

```bash
./bin/build      # builds dist/hctl
./bin/install    # builds and installs ~/.local/bin/hctl (override with PREFIX=...)
```

## Agent Discovery & Skill

Run a single command to discover every configured service, room, light, shade, door/gate, speaker, HVAC zone, lock, camera, AV room, alarm sensor, and exact command syntax (reads local caches in milliseconds; pass `--sync` to refresh):

```bash
hctl inventory --json
hctl skill install     # installs SKILL.md into ~/.agents/skills/hctl and links Claude/Codex/Gemini
```

## Home Assistant

Reuse scripts and scenes already defined in Home Assistant. Set the base URL
and a long-lived access token from your Home Assistant profile on the machine
running the commands (the hub for remote use). Prefer HTTPS or an encrypted
private network. The token may be an `op://` reference.

```bash
export HCTL_HA_URL=https://home.example.org
export HCTL_HA_TOKEN=op://Private/HomeAssistant/token
hctl ha sync                         # cache names and IDs for inventory and completion
hctl ha status light                 # live states by domain
hctl ha status light.desk --json     # one entity, one direct request
hctl ha health --json                # unavailable, unknown, or missing control targets
hctl ha health light                 # narrow this to lights
hctl ha diagnose                     # group by integration and setup state
hctl ha schedules --json             # read automation triggers and recognized actions
```

Reads cover lights, switches, fans, scenes, scripts, sensors, binary sensors,
climate, media players, covers and locks. Hub clients can see these names and states. Health
shows HA's last state change where available. An unknown value can be normal,
for example a scene that has never run. A missing target is absent from the
current snapshot and may have been renamed or become inaccessible.

Writes are off by default. Grant only exact IDs you trust every hub client
and routine to operate. Review scripts, scenes and groups for indirect effects
such as opening a door. No wildcards, arbitrary service calls or script parameters.

```bash
export HCTL_HA_CONTROL=light.desk,switch.lamp,scene.reading,script.movie
hctl ha on light.desk
hctl ha off switch.lamp
hctl ha run scene.reading
hctl ha run script.movie
# Once the script has had time to finish, check its effects in one snapshot.
hctl ha verify light.desk=off media_player.tv=on --json
```

A successful service call means HA accepted the request. `verify` checks exact
state strings once, in argument order, and exits nonzero on mismatch or missing
entities (`actual: null`). It never retries actions. The allowlist applies to
hctl commands only. Protect the underlying HA token separately.

### Scenes and schedules

In **Scenes**, capture a room or select individual lights and switches.
Saving stores an hctl routine. Running sends a single Home Assistant
`scene.apply` request after checking that every target is allowed and online.
The CLI equivalent is `hctl ha apply light.desk=35% switch.lamp=off`.

**Schedules** combines hctl rules with a read-only view of HA automations.
Set `HCTL_HA_UI_URL` to the browser-facing HA origin to enable edit links.
The hub needs permission to read automation configurations. Hub users see
names, times, last triggers and recognized actions, including access schedules.
Templates and unavailable definitions have no predicted run time. Conditions
can prevent an action. Only the next solar event has an exact time.

Scheduling a scene saves an independent copy of its levels as an hctl rule.
It runs in the hub's local time while the hub is online. Editing or deleting
the original scene leaves that copy intact. Keep the hub and HA in the same
time zone. Leave existing HA schedules in HA to avoid duplicate triggers.

### Garage doors and locks

```bash
hctl garage status --json
hctl locks status --json
```

Access has a separate opt-in. On the host that runs hctl, set
`HCTL_HA_ACCESS` to a comma-separated list of exact IDs such as
`cover.workshop,lock.side`. Only covers with the garage device class
are eligible. Check the area and confirm the intended device before acting.

```bash
hctl garage close cover.workshop --confirm
hctl locks lock lock.side --confirm
```

Open and unlock use the same syntax. Commands read the target first and
refuse ambiguous, transitional or incompatible states. Check status after
movement finishes. Any client with hub execution rights can submit confirmed
commands. Restrict hub access before enabling controls.

### House controller

With Home Assistant configured on the hub, Overview includes access points,
permitted scripts and scenes, and room controls. Rooms searches by area,
device name or ID. Systems groups affected entities by integration and entry
state. Expand a group to inspect the exact IDs and last changes.

Registry labels require access to Home Assistant's WebSocket registries.
The hub refreshes these labels every five minutes while in use. If a registry
read fails, the UI flags stale labels and retains REST state access.
`ha diagnose` reports this failure explicitly. Use `ha health` for a plain
state list. An integration in setup retry can explain many unavailable
entities. A shared integration alone does not establish the cause.

## Multi-House Tailscale Hub

> [!CAUTION]
> **Never expose `hctl serve` to the open internet.** `hctl` controls physical locks, gates, alarms, HVAC, cameras, and network infrastructure, and trusts Tailscale identity headers (`Tailscale-User-Login`) when proxied over loopback. Always bind `hctl serve` to `127.0.0.1` (the default) and place it strictly behind a private VPN/overlay such as **Tailscale Serve** (without Tailscale Funnel) or WireGuard.

Run `hctl serve` on an always-on Linux box at each house and expose it privately to your tailnet with Tailscale Serve:

```bash
# On the house hub:
hctl serve setup
hctl serve                       # or enable as a systemd --user service
tailscale serve --bg --https 8787 8787
hctl serve token                 # prints JSON with house name, Tailscale URL & Bearer token
hctl serve clients add laptop    # or mint revocable per-device tokens

# On any laptop/desktop on the tailnet:
hctl connect '<paste JSON from hctl serve token>'
hctl houses                      # list houses (tokens redacted in --json)
hctl use home                    # switch active house (or 'hctl use local')
hctl --house home lutron lights office --live
hctl doctor                      # verify hub connectivity, caches, services & notify daemon
hctl notify                      # stream live hub events (e.g. Ring doorbell) to desktop popup
```

## Deterministic Routines

Save multi-step routines that execute directly in Go:

```bash
hctl routines save "Movie Time" -- lutron light set theater 10 ; c4 room theater source theater/appletv
hctl routines run movie-time
```

## Examples

```bash
# Lutron lights, shades & contact closures
hctl lutron light set office 20
hctl lutron shade lower master-bedroom 20
hctl lutron cco trigger car-gate

# Messana HVAC
hctl messana status
hctl messana set master-bedroom 72

# Pool & Spa
hctl pool status
hctl pool light on
hctl pool temp spa 102

# WiiM multiroom audio
hctl wiim sync
hctl wiim group living-room kitchen patio
hctl wiim groups

# Ring cameras & doorbells
hctl ring status
hctl ring snapshot front-doorbell -o /tmp/gate.jpg

# Control4 theater & Apple TV
hctl c4 room theater source theater/appletv
hctl atv play theater

# ADT Pulse alarm
hctl adt status
hctl adt zones --open
hctl adt arm stay

# Audit log
hctl audit --limit 30
```

## Credentials, Security & Cache

- **Private network only:** `hctl serve` binds to `127.0.0.1:8787` by default and is designed exclusively for private tailnet/VPN access (e.g., `tailscale serve`, never `tailscale funnel` or public port forwarding).
- Per-service credentials live in `~/.config/hctl/<service>.json` (`0600`), written atomically.
- Any secret field starting with `op://` is resolved via the 1Password CLI (`op read`) and never overwritten with resolved plaintext on token refresh.
- Physical-entry commands (`lutron cco trigger`, `august unlock`, `ring open`, `ring mode disarmed`, `adt disarm`) refuse ambiguous multi-target matches and record pre-dispatch audit intent.
- Non-secret topology/discovery caches live in `~/.cache/hctl/` and power instant tab completion.

## Dynamic Shell Autocomplete

```bash
# bash
eval "$(hctl completion bash)"

# zsh
eval "$(hctl completion zsh)"

# fish
hctl completion fish | source
```

## Omarchy Doorbell Plugin

`omarchy-plugin/dhh.hctl/` provides an Omarchy Quickshell bar widget and live snapshot `PopupCard` driven by `hctl notify`.

## Local media players

Register each player by private IP on the machine that runs the commands.
Use a DHCP reservation so the address stays with the same device.
Registration is local only. The hub can use registered names in routines.

```bash
hctl --local roku add den 10.0.0.20
hctl --local sonos add studio 10.0.0.21
hctl --local heos add receiver 10.0.0.22

hctl roku status den --json
hctl roku toggle den
hctl sonos pause studio
hctl heos status receiver
```

All three support `list`, `status <player>`, `remove <player>` and `--json`.
Use the exact name or slug. No broadcast or partial matching.

- Roku reports the active app. `toggle` sends the Play key once. Other keys
  are `home`, `back`, `up`, `down`, `left`, `right` and `select`. ECP must be
  enabled on the player (HTTP 8060).
- Sonos supports `play`, `pause`, `next` and `prev` via AVTransport (HTTP 1400).
  For grouped rooms, address the group coordinator.
- HEOS supports `play`, `pause` and `stop` via TCP 1255. The hub resolves the
  player ID from the registered IP on each connection. Group playback can
  affect other speakers in the group.

An accepted command means the player acknowledged it. Query status to check
the result. Registration does not contact the device.
