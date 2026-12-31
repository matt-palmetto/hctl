package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/dhh/hctl/internal/config"
	"github.com/dhh/hctl/internal/output"
)

// Rule defines a declarative home automation triggered by events (e.g. Lutron keypad press,
// Ring ding, Nest person), solar events (sunrise/sunset), or daily schedules.
type Rule struct {
	Name        string     `json:"name"`
	Slug        string     `json:"slug"`
	Enabled     bool       `json:"enabled"`
	Trigger     string     `json:"trigger"`                // "event", "sun", "schedule"
	Source      string     `json:"source,omitempty"`       // for event: "lutron", "ring", "nest"
	Kind        string     `json:"kind,omitempty"`         // for event: "button", "ding", "person", "chime"
	Device      string     `json:"device,omitempty"`       // optional slug or substring match
	Value       string     `json:"value,omitempty"`        // optional exact value match (e.g. button number)
	SunEvent    string     `json:"sun_event,omitempty"`    // "sunrise" or "sunset"
	OffsetMin   int        `json:"offset_min,omitempty"`   // +/- minutes relative to sunrise/sunset
	Time        string     `json:"time,omitempty"`         // "HH:MM" local 24h for schedule
	Days        []string   `json:"days,omitempty"`         // optional ["mon","tue",...]
	CooldownSec int        `json:"cooldown_sec,omitempty"` // minimum seconds between event firings
	Routine     string     `json:"routine,omitempty"`      // routine slug/name to run
	Steps       [][]string `json:"steps,omitempty"`        // direct hctl command steps
	AlertTitle  string     `json:"alert_title,omitempty"`  // optional alert banner notification
	AlertMsg    string     `json:"alert_message,omitempty"`
	LastFired   string     `json:"last_fired,omitempty"`
}

type RuleEngine struct {
	rulesPath string
	store     *Store
	events    *EventHub
	stateHub  *StateHub
	execFn    func(context.Context, []string, string) (string, error)
	lat       float64
	lon       float64

	mu             sync.Mutex
	lastEventFire  map[string]time.Time
	seenEvents     map[string]time.Time
	lastDailyFire  map[string]string // rule slug -> YYYY-MM-DD
	spaHeatSince   time.Time
	watchdogAlerts map[string]time.Time
}

func NewRuleEngine(dir string, store *Store, events *EventHub, stateHub *StateHub, lat, lon float64, execFn func(context.Context, []string, string) (string, error)) (*RuleEngine, error) {
	if dir == "" {
		cfgDir, err := config.ConfigDir()
		if err != nil {
			return nil, err
		}
		dir = cfgDir
	}
	return &RuleEngine{
		rulesPath:      filepath.Join(dir, "rules.json"),
		store:          store,
		events:         events,
		stateHub:       stateHub,
		execFn:         execFn,
		lat:            lat,
		lon:            lon,
		lastEventFire:  map[string]time.Time{},
		seenEvents:     map[string]time.Time{},
		lastDailyFire:  map[string]string{},
		watchdogAlerts: map[string]time.Time{},
	}, nil
}

func (re *RuleEngine) loadRulesLocked() ([]Rule, error) {
	b, err := os.ReadFile(re.rulesPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var list []Rule
	if err := json.Unmarshal(b, &list); err != nil {
		return nil, err
	}
	return list, nil
}

func (re *RuleEngine) saveRulesLocked(list []Rule) error {
	sort.Slice(list, func(i, j int) bool { return list[i].Slug < list[j].Slug })
	b, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	return config.WriteFileAtomic(re.rulesPath, append(b, '\n'), 0o600, 0o700)
}

func (re *RuleEngine) List() []Rule {
	re.mu.Lock()
	defer re.mu.Unlock()
	list, _ := re.loadRulesLocked()
	if list == nil {
		return []Rule{}
	}
	return list
}

var errRuleExists = errors.New("a rule with this name already exists")

func (re *RuleEngine) Save(r Rule) error {
	return re.save(r, false)
}

func (re *RuleEngine) save(r Rule, createOnly bool) error {
	r.Name = strings.TrimSpace(r.Name)
	if r.Name == "" {
		return errors.New("rule name is required")
	}
	r.Slug = output.Slug(r.Name)
	if r.Slug == "" {
		return errors.New("invalid rule name")
	}
	r.Trigger = strings.ToLower(strings.TrimSpace(r.Trigger))
	switch r.Trigger {
	case "event":
		if r.Source == "" {
			return errors.New("event rule requires source (lutron, ring, nest)")
		}
	case "sun":
		r.SunEvent = strings.ToLower(strings.TrimSpace(r.SunEvent))
		if r.SunEvent != "sunrise" && r.SunEvent != "sunset" {
			return errors.New("sun rule requires sun_event of sunrise or sunset")
		}
	case "schedule":
		if _, err := time.Parse("15:04", r.Time); err != nil {
			return errors.New("schedule rule requires time in HH:MM 24h format")
		}
	default:
		return fmt.Errorf("unsupported trigger %q (use event, sun, or schedule)", r.Trigger)
	}
	if r.Routine == "" && len(r.Steps) == 0 && r.AlertTitle == "" {
		return errors.New("rule requires a routine, steps, or alert_title")
	}
	for _, st := range r.Steps {
		if err := ValidateExecArgs(st, false); err != nil {
			return err
		}
	}

	re.mu.Lock()
	defer re.mu.Unlock()
	list, err := re.loadRulesLocked()
	if err != nil {
		return err
	}
	updated := false
	for i := range list {
		if list[i].Slug == r.Slug {
			if createOnly {
				return errRuleExists
			}
			if r.LastFired == "" {
				r.LastFired = list[i].LastFired
			}
			list[i] = r
			updated = true
			break
		}
	}
	if !updated {
		list = append(list, r)
	}
	return re.saveRulesLocked(list)
}

func (re *RuleEngine) SetEnabled(query string, enabled bool) (bool, error) {
	qSlug := output.Slug(query)
	re.mu.Lock()
	defer re.mu.Unlock()
	list, err := re.loadRulesLocked()
	if err != nil {
		return false, err
	}
	for i := range list {
		if list[i].Slug == qSlug || strings.EqualFold(list[i].Name, strings.TrimSpace(query)) {
			list[i].Enabled = enabled
			return true, re.saveRulesLocked(list)
		}
	}
	return false, nil
}

func (re *RuleEngine) Delete(query string) (bool, error) {
	qSlug := output.Slug(query)
	re.mu.Lock()
	defer re.mu.Unlock()
	list, err := re.loadRulesLocked()
	if err != nil {
		return false, err
	}
	out := make([]Rule, 0, len(list))
	deleted := false
	for _, r := range list {
		if r.Slug == qSlug || strings.EqualFold(r.Name, strings.TrimSpace(query)) {
			deleted = true
			continue
		}
		out = append(out, r)
	}
	if !deleted {
		return false, nil
	}
	return true, re.saveRulesLocked(out)
}

func (re *RuleEngine) Start(ctx context.Context) {
	// 1. Subscribe to live EventHub for instant event-driven rules (Lutron keypads, Ring, Nest).
	if re.events != nil {
		ch, unsub := re.events.Subscribe()
		go func() {
			defer unsub()
			for {
				select {
				case <-ctx.Done():
					return
				case ev := <-ch:
					re.handleEvent(ctx, ev)
				}
			}
		}()
	}

	// 2. Minute ticker for sunrise/sunset & daily schedule rules + 5-min watchdog checks.
	go func() {
		tick := time.NewTicker(30 * time.Second)
		defer tick.Stop()
		var lastWatchdog time.Time
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-tick.C:
				re.evaluateTimedRules(ctx, now)
				if time.Since(lastWatchdog) >= 5*time.Minute {
					lastWatchdog = now
					re.evaluateWatchdogs(now)
				}
			}
		}
	}()
}

func (re *RuleEngine) handleEvent(ctx context.Context, ev HouseEvent) {
	if ev.Test || ev.Source == "state" || ev.Source == "rule" || ev.Source == "watchdog" {
		return
	}
	if ev.ID != "" {
		re.mu.Lock()
		if _, dup := re.seenEvents[ev.ID]; dup {
			re.mu.Unlock()
			return
		}
		re.seenEvents[ev.ID] = time.Now()
		if len(re.seenEvents) > 256 {
			cutoff := time.Now().Add(-10 * time.Minute)
			for k, t := range re.seenEvents {
				if t.Before(cutoff) {
					delete(re.seenEvents, k)
				}
			}
		}
		re.mu.Unlock()
	}
	rules := re.List()
	for _, r := range rules {
		if !r.Enabled || r.Trigger != "event" {
			continue
		}
		if !strings.EqualFold(r.Source, ev.Source) {
			continue
		}
		if r.Kind != "" && !strings.EqualFold(r.Kind, ev.Kind) {
			continue
		}
		if r.Device != "" {
			want := strings.ToLower(strings.TrimSpace(r.Device))
			if !strings.Contains(strings.ToLower(ev.Device), want) && !strings.Contains(strings.ToLower(ev.Name), want) {
				continue
			}
		}
		if r.Value != "" && strings.TrimSpace(ev.Value) != strings.TrimSpace(r.Value) {
			continue
		}
		cd := time.Duration(r.CooldownSec) * time.Second
		if cd <= 0 {
			cd = 3 * time.Second
		}
		re.mu.Lock()
		if prev, ok := re.lastEventFire[r.Slug]; ok && time.Since(prev) < cd {
			re.mu.Unlock()
			continue
		}
		re.lastEventFire[r.Slug] = time.Now()
		re.mu.Unlock()

		go re.fireRule(ctx, r, "rule:"+r.Slug)
	}
}

func (re *RuleEngine) evaluateTimedRules(ctx context.Context, now time.Time) {
	today := now.Format("2006-01-02")
	dayName := strings.ToLower(now.Format("Mon"))
	rules := re.List()
	for _, r := range rules {
		if !r.Enabled || (r.Trigger != "sun" && r.Trigger != "schedule") {
			continue
		}
		if len(r.Days) > 0 && !containsFold(r.Days, dayName) {
			continue
		}
		re.mu.Lock()
		already := re.lastDailyFire[r.Slug] == today
		re.mu.Unlock()
		if already {
			continue
		}

		var target time.Time
		switch r.Trigger {
		case "schedule":
			t, err := time.Parse("15:04", r.Time)
			if err != nil {
				continue
			}
			target = time.Date(now.Year(), now.Month(), now.Day(), t.Hour(), t.Minute(), 0, 0, now.Location())
		case "sun":
			if re.lat == 0 && re.lon == 0 {
				continue
			}
			sr, ss, ok := SolarTimes(now, re.lat, re.lon)
			if !ok {
				continue
			}
			if r.SunEvent == "sunrise" {
				target = sr
			} else {
				target = ss
			}
			target = target.Add(time.Duration(r.OffsetMin) * time.Minute)
		}

		// Fire within a 3-minute window at/after target so restarts don't miss or double-fire.
		diff := now.Sub(target)
		if diff >= 0 && diff < 3*time.Minute {
			re.mu.Lock()
			re.lastDailyFire[r.Slug] = today
			re.mu.Unlock()
			go re.fireRule(ctx, r, "rule:"+r.Slug)
		}
	}
}

func (re *RuleEngine) FireBySlug(ctx context.Context, query string) (Rule, bool) {
	qSlug := output.Slug(query)
	for _, r := range re.List() {
		if r.Slug == qSlug || strings.EqualFold(r.Name, strings.TrimSpace(query)) {
			re.fireRule(ctx, r, "rule-test:"+r.Slug)
			return r, true
		}
	}
	return Rule{}, false
}

func (re *RuleEngine) fireRule(ctx context.Context, r Rule, source string) {
	runCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()

	var execAdapter func(context.Context, []string) (string, error)
	if re.execFn != nil {
		execAdapter = func(cctx context.Context, args []string) (string, error) {
			return re.execFn(cctx, args, source)
		}
	}
	if r.Routine != "" && re.store != nil {
		if rt, ok := re.store.GetRoutine(r.Routine); ok {
			RunRoutine(runCtx, rt, source, execAdapter)
		}
	}
	if len(r.Steps) > 0 {
		RunRoutine(runCtx, Routine{Name: r.Name, Slug: r.Slug, Steps: r.Steps}, source, execAdapter)
	}
	if r.AlertTitle != "" && re.events != nil {
		re.events.Publish(HouseEvent{
			ID:      fmt.Sprintf("rule-%s-%d", r.Slug, time.Now().UnixMilli()),
			Source:  "rule",
			Kind:    "alert",
			Device:  r.Slug,
			Name:    r.AlertTitle,
			Message: r.AlertMsg,
		})
	}

	// Persist LastFired timestamp.
	re.mu.Lock()
	if list, err := re.loadRulesLocked(); err == nil {
		for i := range list {
			if list[i].Slug == r.Slug {
				list[i].LastFired = time.Now().UTC().Format(time.RFC3339)
				_ = re.saveRulesLocked(list)
				break
			}
		}
	}
	re.mu.Unlock()
}

// evaluateWatchdogs inspects warm StateHub telemetry for actionable anomalies (late unlocked door,
// forgotten spa heater, etc.) and emits non-spammy alerts with 1-click fixes.
func (re *RuleEngine) evaluateWatchdogs(now time.Time) {
	if re.stateHub == nil || re.events == nil {
		return
	}
	snap := re.stateHub.Snapshot()

	// 1. Unlocked door late at night (22:00..05:59 local time).
	if (now.Hour() >= 22 || now.Hour() < 6) && len(snap.August) > 0 {
		var locks []struct {
			Name   string `json:"name"`
			Slug   string `json:"slug"`
			Status string `json:"status"`
		}
		if json.Unmarshal(snap.August, &locks) == nil {
			for _, lk := range locks {
				if strings.EqualFold(lk.Status, "unlocked") && re.canWatchdogAlert("lock:"+lk.Slug, 2*time.Hour) {
					re.events.Publish(HouseEvent{
						ID:          fmt.Sprintf("wd-lock-%s-%d", lk.Slug, now.Unix()),
						Source:      "watchdog",
						Kind:        "alert",
						Device:      lk.Slug,
						Name:        lk.Name + " Unlocked",
						Message:     fmt.Sprintf("%s is still unlocked late at night", lk.Name),
						ActionLabel: "Lock " + lk.Name,
						ActionArgs:  []string{"august", "lock", lk.Slug},
					})
				}
			}
		}
	}

	// 2. Spa heater left running for more than 4 hours straight.
	if len(snap.Pool) > 0 {
		var p struct {
			SpaHeater string `json:"spa_heater"`
		}
		if json.Unmarshal(snap.Pool, &p) == nil {
			heating := p.SpaHeater != "" && !strings.EqualFold(p.SpaHeater, "off")
			re.mu.Lock()
			if heating {
				if re.spaHeatSince.IsZero() {
					re.spaHeatSince = now
				}
				dur := now.Sub(re.spaHeatSince)
				re.mu.Unlock()
				if dur >= 4*time.Hour && re.canWatchdogAlert("spa-heat", 2*time.Hour) {
					re.events.Publish(HouseEvent{
						ID:          fmt.Sprintf("wd-spa-%d", now.Unix()),
						Source:      "watchdog",
						Kind:        "alert",
						Device:      "spa",
						Name:        "Spa Heater On > 4h",
						Message:     fmt.Sprintf("Spa heater has been running for %d hours", int(dur.Hours())),
						ActionLabel: "Turn Off Spa Heater",
						ActionArgs:  []string{"pool", "heater", "spa", "off"},
					})
				}
			} else {
				re.spaHeatSince = time.Time{}
				re.mu.Unlock()
			}
		}
	}
}

func (re *RuleEngine) canWatchdogAlert(key string, cooldown time.Duration) bool {
	re.mu.Lock()
	defer re.mu.Unlock()
	if prev, ok := re.watchdogAlerts[key]; ok && time.Since(prev) < cooldown {
		return false
	}
	re.watchdogAlerts[key] = time.Now()
	return true
}

func containsFold(list []string, target string) bool {
	for _, s := range list {
		if strings.EqualFold(strings.TrimSpace(s), target) {
			return true
		}
	}
	return false
}

// SolarTimes returns local sunrise and sunset times for the given date and lat/lon
// using the standard NOAA sunrise equation (zenith 90.833°).
func SolarTimes(date time.Time, lat, lon float64) (sunrise, sunset time.Time, ok bool) {
	y, m, d := date.Date()
	dayOfYear := float64(time.Date(y, m, d, 12, 0, 0, 0, time.UTC).YearDay())
	gamma := 2 * math.Pi / 365.0 * (dayOfYear - 1)
	eqTime := 229.18 * (0.000075 + 0.001868*math.Cos(gamma) - 0.032077*math.Sin(gamma) -
		0.014615*math.Cos(2*gamma) - 0.040849*math.Sin(2*gamma))
	decl := 0.006918 - 0.399912*math.Cos(gamma) + 0.070257*math.Sin(gamma) -
		0.006758*math.Cos(2*gamma) + 0.000907*math.Sin(2*gamma) -
		0.002697*math.Cos(3*gamma) + 0.00148*math.Sin(3*gamma)

	latRad := lat * math.Pi / 180.0
	zenith := 90.833 * math.Pi / 180.0
	cosHA := (math.Cos(zenith)/(math.Cos(latRad)*math.Cos(decl)) - math.Tan(latRad)*math.Tan(decl))
	if cosHA < -1 || cosHA > 1 {
		return time.Time{}, time.Time{}, false
	}
	haDeg := math.Acos(cosHA) * 180.0 / math.Pi

	sunriseMinUTC := 720.0 - 4.0*(lon+haDeg) - eqTime
	sunsetMinUTC := 720.0 - 4.0*(lon-haDeg) - eqTime

	baseUTC := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	sunrise = baseUTC.Add(time.Duration(sunriseMinUTC * float64(time.Minute))).In(date.Location())
	sunset = baseUTC.Add(time.Duration(sunsetMinUTC * float64(time.Minute))).In(date.Location())
	return sunrise, sunset, true
}
