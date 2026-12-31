package remote

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/dhh/hctl/internal/complete"
	"github.com/dhh/hctl/internal/config"
	"github.com/dhh/hctl/internal/output"
	"github.com/dhh/hctl/internal/server"
)

type House struct {
	Name  string `json:"name"`
	URL   string `json:"url"`
	Token string `json:"token"`
}

// PublicHouse omits Token so JSON output never leaks hub Bearer credentials.
type PublicHouse struct {
	Name     string `json:"name"`
	URL      string `json:"url"`
	HasToken bool   `json:"has_token"`
}

type PublicStore struct {
	Active string                 `json:"active,omitempty"`
	Houses map[string]PublicHouse `json:"houses"`
}

type Store struct {
	Active string           `json:"active,omitempty"` // slug of active remote house, or "" for local
	Houses map[string]House `json:"houses,omitempty"`
}

func LoadStrict() (Store, error) {
	var st Store
	if err := config.LoadOptional("remotes", &st); err != nil {
		return Store{}, fmt.Errorf("load remotes.json: %w", err)
	}
	if st.Houses == nil {
		st.Houses = map[string]House{}
	}
	return st, nil
}

func Load() Store {
	st, err := LoadStrict()
	if err != nil {
		return Store{Houses: map[string]House{}}
	}
	return st
}

func Save(st Store) error {
	return config.Save("remotes", st)
}

func PublicView(st Store) PublicStore {
	out := PublicStore{
		Active: st.Active,
		Houses: make(map[string]PublicHouse, len(st.Houses)),
	}
	for k, h := range st.Houses {
		out.Houses[k] = PublicHouse{
			Name:     h.Name,
			URL:      h.URL,
			HasToken: h.Token != "",
		}
	}
	return out
}

// ResolveHouse selects an explicit house, then HCTL_REMOTE, then the saved
// active house. Only a successful result with an empty URL means local mode.
func ResolveHouse(query string) (House, string, error) {
	if query == "" {
		if envURL := os.Getenv("HCTL_REMOTE"); envURL != "" {
			h := House{
				Name:  config.EnvOr("HCTL_HOUSE", "remote"),
				URL:   strings.TrimRight(envURL, "/"),
				Token: os.Getenv("HCTL_TOKEN"),
			}
			return checkedHouse(h, output.Slug(h.Name))
		}
	}

	st, err := LoadStrict()
	if err != nil {
		return House{}, "", err
	}
	if query == "" {
		if st.Active == "" {
			return House{}, "", nil
		}
		h, ok := st.Houses[st.Active]
		if !ok {
			return House{}, "", fmt.Errorf("unknown active house %q (run 'hctl use <house|local>')", st.Active)
		}
		return checkedHouse(h, st.Active)
	}

	slug := output.Slug(query)
	if h, ok := st.Houses[slug]; ok {
		return checkedHouse(h, slug)
	}
	for k, h := range st.Houses {
		if strings.EqualFold(h.Name, strings.TrimSpace(query)) {
			return checkedHouse(h, k)
		}
	}
	return House{}, "", fmt.Errorf("unknown house %q (run 'hctl houses')", query)
}

func checkedHouse(h House, slug string) (House, string, error) {
	if strings.TrimSpace(h.URL) == "" {
		return House{}, "", fmt.Errorf("house %q has no hub URL", slug)
	}
	return h, slug, nil
}

func newHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout}
}

func apiReq(ctx context.Context, h House, method, path string, payload any, timeout time.Duration) ([]byte, int, error) {
	var body io.Reader
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return nil, 0, err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(h.URL, "/")+path, body)
	if err != nil {
		return nil, 0, err
	}
	if h.Token != "" {
		req.Header.Set("Authorization", "Bearer "+h.Token)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if host, err := os.Hostname(); err == nil && host != "" {
		req.Header.Set("X-Hctl-Source", "remote:"+host)
	}
	resp, err := newHTTPClient(timeout).Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	return b, resp.StatusCode, err
}

// CheckHub probes /api/info on a remote house hub for health/diagnostics.
func CheckHub(ctx context.Context, h House) (map[string]any, time.Duration, error) {
	start := time.Now()
	b, code, err := apiReq(ctx, h, http.MethodGet, "/api/info", nil, 5*time.Second)
	dur := time.Since(start)
	if err != nil {
		return nil, dur, err
	}
	if code < 200 || code >= 300 {
		return nil, dur, fmt.Errorf("http %d: %s", code, strings.TrimSpace(string(b)))
	}
	var info map[string]any
	if err := json.Unmarshal(b, &info); err != nil {
		return nil, dur, fmt.Errorf("invalid JSON from hub: %w", err)
	}
	return info, dur, nil
}

// Exec proxies an hctl command to the target remote house server and writes its stdout/stderr.
func Exec(ctx context.Context, h House, args []string) (int, error) {
	// Special-case `ring snapshot` and `nest snapshot` so the JPEG is saved on THIS client machine rather than the remote hub.
	if len(args) >= 2 && (args[0] == "ring" || args[0] == "nest") && (args[1] == "snapshot" || args[1] == "snap") {
		return execRemoteSnapshot(ctx, h, args[0], args[2:])
	}
	b, code, err := apiReq(ctx, h, http.MethodPost, "/api/exec", map[string]any{"args": args}, 35*time.Second)
	if err != nil {
		return 1, fmt.Errorf("remote %s (%s): %w", h.Name, h.URL, err)
	}
	if code < 200 || code >= 300 {
		return 1, fmt.Errorf("remote %s failed (http %d): %s", h.Name, code, strings.TrimSpace(string(b)))
	}
	var res struct {
		Stdout   string `json:"stdout"`
		Stderr   string `json:"stderr"`
		ExitCode int    `json:"exit_code"`
	}
	if err := json.Unmarshal(b, &res); err != nil {
		return 1, err
	}
	if res.Stdout != "" {
		_, _ = os.Stdout.WriteString(res.Stdout)
	}
	if res.Stderr != "" {
		_, _ = os.Stderr.WriteString(res.Stderr)
	}
	return res.ExitCode, nil
}

func execRemoteSnapshot(ctx context.Context, h House, svc string, args []string) (int, error) {
	args, asJSON := output.ExtractJSONFlag(args)
	var query, outPath string
	for i := 0; i < len(args); i++ {
		if (args[i] == "-o" || args[i] == "--out") && i+1 < len(args) {
			outPath = args[i+1]
			i++
		} else if query == "" {
			query = args[i]
		}
	}
	path := fmt.Sprintf("/api/%s/snapshot?device=%s", svc, url.QueryEscape(query))
	b, code, err := apiReq(ctx, h, http.MethodGet, path, nil, 25*time.Second)
	if err != nil {
		return 1, err
	}
	if code < 200 || code >= 300 {
		return 1, fmt.Errorf("remote snapshot failed (http %d): %s", code, strings.TrimSpace(string(b)))
	}
	if outPath == "" {
		slug := output.Slug(query)
		if slug == "" {
			slug = "camera"
		}
		outPath = filepath.Join(os.TempDir(), fmt.Sprintf("%s-%s.jpg", svc, slug))
	}
	if err := config.WriteFileAtomic(outPath, b, 0o600, 0o755); err != nil {
		return 1, err
	}
	if asJSON {
		_ = output.PrintJSON(os.Stdout, map[string]any{"device": query, "path": outPath, "bytes": len(b)})
		return 0, nil
	}
	fmt.Printf("Saved snapshot -> %s (%d bytes)\n", outPath, len(b))
	return 0, nil
}

// CompleteRemote forwards __complete to the active remote hub so tab-completion reflects that house's devices!
func CompleteRemote(ctx context.Context, h House, args []string) bool {
	cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	b, code, err := apiReq(cctx, h, http.MethodPost, "/api/exec", map[string]any{"args": append([]string{"__complete"}, args...)}, 2*time.Second)
	if err != nil || code != http.StatusOK {
		return false
	}
	var res struct {
		Stdout string `json:"stdout"`
	}
	if json.Unmarshal(b, &res) != nil {
		return false
	}
	_, _ = os.Stdout.WriteString(res.Stdout)
	return true
}

func isLocalHTTPURL(rawURL string) bool {
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

func RunConnect(ctx context.Context, args []string) error {
	args, asJSON := output.ExtractJSONFlag(args)
	allowInsecure := false
	var pos []string
	for _, a := range args {
		if a == "--allow-insecure-http" {
			allowInsecure = true
			continue
		}
		pos = append(pos, a)
	}
	args = pos
	var name, rawURL, token string
	if len(args) == 1 && strings.HasPrefix(strings.TrimSpace(args[0]), "{") {
		var tok struct {
			House string `json:"house"`
			URL   string `json:"url"`
			Token string `json:"token"`
		}
		if err := json.Unmarshal([]byte(args[0]), &tok); err != nil {
			return fmt.Errorf("parse token json: %w", err)
		}
		name, rawURL, token = tok.House, tok.URL, tok.Token
	} else if len(args) >= 3 {
		name, rawURL, token = args[0], args[1], args[2]
	} else {
		var err error
		name, err = config.PromptLine("House name (e.g. home)", "home")
		if err != nil {
			return err
		}
		rawURL, err = config.PromptLine("Hub Tailscale URL", "https://")
		if err != nil {
			return err
		}
		token, err = config.PromptPassword("Hub Bearer token")
		if err != nil {
			return err
		}
	}

	rawURL = strings.TrimRight(strings.TrimSpace(rawURL), "/")
	token = strings.TrimSpace(token)
	if !strings.HasPrefix(rawURL, "https://") {
		if strings.HasPrefix(rawURL, "http://") && (isLocalHTTPURL(rawURL) || allowInsecure) {
			// Localhost or explicitly opted-in HTTP allowed.
		} else if strings.HasPrefix(rawURL, "http://") {
			return errors.New("refusing cleartext http:// for remote hub (use https://, or pass --allow-insecure-http)")
		} else {
			return errors.New("hub URL must start with https://")
		}
	}

	h := House{Name: name, URL: rawURL, Token: token}
	b, code, err := apiReq(ctx, h, http.MethodGet, "/api/info", nil, 8*time.Second)
	if err != nil {
		return fmt.Errorf("cannot reach hub %s: %w", rawURL, err)
	}
	if code < 200 || code >= 300 {
		return fmt.Errorf("hub rejected connection (http %d): %s", code, strings.TrimSpace(string(b)))
	}
	var info struct {
		HouseName string `json:"house_name"`
	}
	if err := json.Unmarshal(b, &info); err != nil || strings.TrimSpace(info.HouseName) == "" {
		return fmt.Errorf("unexpected response from %s/api/info (not an hctl hub?)", rawURL)
	}
	if h.Name == "" {
		h.Name = info.HouseName
	}

	slug := output.Slug(h.Name)
	st, err := LoadStrict()
	if err != nil {
		return err
	}
	st.Houses[slug] = h
	st.Active = slug
	if err := Save(st); err != nil {
		return err
	}
	if asJSON {
		return output.PrintJSON(os.Stdout, map[string]any{"slug": slug, "house": h.Name, "url": h.URL, "active": true})
	}
	fmt.Printf("Connected and switched to %s (%s).\n", h.Name, h.URL)
	return nil
}

func RunUse(args []string) error {
	args, asJSON := output.ExtractJSONFlag(args)
	if len(args) < 1 {
		return errors.New("usage: hctl use <house-slug|local>")
	}
	target := output.Slug(args[0])
	st, err := LoadStrict()
	if err != nil {
		return err
	}
	if target == "local" || target == "none" {
		st.Active = ""
		if err := Save(st); err != nil {
			return err
		}
		if asJSON {
			return output.PrintJSON(os.Stdout, map[string]string{"active": "local"})
		}
		fmt.Println("Switched to local mode.")
		return nil
	}
	h, ok := st.Houses[target]
	if !ok {
		return fmt.Errorf("unknown house %q (run 'hctl houses' or 'hctl connect')", args[0])
	}
	st.Active = target
	if err := Save(st); err != nil {
		return err
	}
	if asJSON {
		return output.PrintJSON(os.Stdout, map[string]any{"active": target, "name": h.Name, "url": h.URL})
	}
	fmt.Printf("Switched active house -> %s (%s)\n", h.Name, h.URL)
	return nil
}

func RunHouses(args []string) error {
	_, asJSON := output.ExtractJSONFlag(args)
	st, err := LoadStrict()
	if err != nil {
		return err
	}
	if asJSON {
		return output.PrintJSON(os.Stdout, PublicView(st))
	}
	keys := make([]string, 0, len(st.Houses))
	for k := range st.Houses {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	rows := [][]string{{"local", "Local machine", "-", activeMark(st.Active == "")}}
	for _, k := range keys {
		h := st.Houses[k]
		rows = append(rows, []string{k, h.Name, h.URL, activeMark(st.Active == k)})
	}
	output.Table(os.Stdout, []string{"SLUG", "NAME", "URL", "ACTIVE"}, rows)
	return nil
}

func activeMark(on bool) string {
	if on {
		return "*"
	}
	return ""
}

// RunNotify subscribes to the target hub's /api/events SSE stream and displays interactive Omarchy notifications.
func RunNotify(ctx context.Context, houseOverride string, args []string) error {
	houseArg := houseOverride
	for i := 0; i < len(args); i++ {
		if (args[i] == "--house" || args[i] == "-H") && i+1 < len(args) {
			houseArg = args[i+1]
			i++
		}
	}

	h, houseSlug, err := ResolveHouse(houseArg)
	if err != nil {
		return err
	}
	if h.URL == "" {
		cfg, err := server.LoadConfig()
		if err != nil {
			return err
		}
		h = House{Name: cfg.HouseName, URL: "http://" + cfg.Listen, Token: cfg.AuthToken}
		houseSlug = output.Slug(cfg.HouseName)
	}

	// Ensure alert.json exists so the Omarchy plugin FileView watches cleanly with no missing-file warning.
	if _, err := config.LoadCacheBytes("alert.json"); err != nil {
		_ = config.SaveCacheJSON("alert.json", map[string]any{})
	}
	fmt.Fprintf(os.Stderr, "hctl notify listening on %s (%s)...\n", h.Name, h.URL)
	notified := &notifyTracker{seen: map[string]time.Time{}}
	lastEventID := ""
	for {
		err := streamEvents(ctx, h, houseSlug, notified, &lastEventID)
		if ctx.Err() != nil {
			return nil
		}
		fmt.Fprintf(os.Stderr, "event stream disconnected (%v), reconnecting in 3s...\n", err)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(3 * time.Second):
		}
	}
}

type notifyTracker struct {
	mu      sync.Mutex
	seen    map[string]time.Time
	seq     uint64
	lastSeq uint64
}

func (n *notifyTracker) nextSeq() uint64 {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.seq++
	return n.seq
}

func (n *notifyTracker) shouldWriteAlert(seq uint64) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	if seq < n.lastSeq {
		return false
	}
	n.lastSeq = seq
	return true
}

func (n *notifyTracker) mark(id string) bool {
	if id == "" {
		return true
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	now := time.Now()
	for k, t := range n.seen {
		if now.Sub(t) > 10*time.Minute {
			delete(n.seen, k)
		}
	}
	if _, exists := n.seen[id]; exists {
		return false
	}
	n.seen[id] = now
	return true
}

func streamEvents(ctx context.Context, h House, houseSlug string, tracker *notifyTracker, lastEventID *string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(h.URL, "/")+"/api/events", nil)
	if err != nil {
		return err
	}
	if h.Token != "" {
		req.Header.Set("Authorization", "Bearer "+h.Token)
	}
	req.Header.Set("Accept", "text/event-stream")
	if lastEventID != nil && *lastEventID != "" {
		req.Header.Set("Last-Event-ID", *lastEventID)
	}

	sseClient := &http.Client{
		Transport: &http.Transport{
			ResponseHeaderTimeout: 15 * time.Second,
		},
	}
	resp, err := sseClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("http %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}

	// Server sends `: ping` every 25s; if nothing arrives for 65s, force-close to reconnect promptly.
	const idleTimeout = 65 * time.Second
	timedOut := false
	var timeoutMu sync.Mutex
	watchdog := time.AfterFunc(idleTimeout, func() {
		timeoutMu.Lock()
		timedOut = true
		timeoutMu.Unlock()
		_ = resp.Body.Close()
	})
	defer watchdog.Stop()

	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		watchdog.Reset(idleTimeout)
		line := sc.Text()
		if id, ok := strings.CutPrefix(line, "id:"); ok {
			if lastEventID != nil {
				*lastEventID = strings.TrimSpace(id)
			}
			continue
		}
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		raw := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if raw == "" {
			continue
		}
		var ev server.HouseEvent
		if json.Unmarshal([]byte(raw), &ev) != nil {
			continue
		}
		if ev.ID != "" && lastEventID != nil {
			*lastEventID = ev.ID
		}
		// Ignore background state-sync events so they don't overwrite real alerts or pop desktop notifications.
		if ev.Source == "state" || ev.Kind == "updated" {
			continue
		}
		seq := tracker.nextSeq()
		go handleDesktopNotification(ctx, h, houseSlug, ev, tracker, seq)
	}
	timeoutMu.Lock()
	wasTimeout := timedOut
	timeoutMu.Unlock()
	if wasTimeout {
		return errors.New("SSE heartbeat timeout")
	}
	return sc.Err()
}

func pruneOldSnapshots(dir string, keep int) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type snapFile struct {
		path string
		mod  time.Time
	}
	var snaps []snapFile
	for _, e := range entries {
		if e.IsDir() || !strings.HasPrefix(e.Name(), "snap-") || !strings.HasSuffix(e.Name(), ".jpg") {
			continue
		}
		if info, err := e.Info(); err == nil {
			snaps = append(snaps, snapFile{path: filepath.Join(dir, e.Name()), mod: info.ModTime()})
		}
	}
	if len(snaps) <= keep {
		return
	}
	sort.Slice(snaps, func(i, j int) bool { return snaps[i].mod.After(snaps[j].mod) })
	for _, old := range snaps[keep:] {
		_ = os.Remove(old.path)
	}
}

func safeSnapshotID(id string) string {
	id = filepath.Base(strings.TrimSpace(id))
	if id == "" || id == "." || id == ".." {
		return ""
	}
	for _, r := range id {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_') {
			return ""
		}
	}
	return id
}

func handleDesktopNotification(ctx context.Context, h House, houseSlug string, ev server.HouseEvent, tracker *notifyTracker, seq uint64) {
	var snapPath string
	if safeID := safeSnapshotID(ev.SnapshotID); safeID != "" {
		if jpg, code, err := apiReq(ctx, h, http.MethodGet, "/api/snapshot/"+safeID, nil, 10*time.Second); err == nil && code == http.StatusOK && len(jpg) > 0 {
			snapDir, _ := config.CacheDir()
			if snapDir == "" {
				snapDir = os.TempDir()
			}
			snapPath = filepath.Join(snapDir, fmt.Sprintf("snap-%s.jpg", safeID))
			if config.WriteFileAtomic(snapPath, jpg, 0o600, 0o700) == nil {
				pruneOldSnapshots(snapDir, 10)
			}
		}
	}

	// Only write alert.json if no newer event has already been published (prevents stale snapshot races).
	if tracker == nil || tracker.shouldWriteAlert(seq) {
		alert := map[string]any{
			"id":           ev.ID,
			"house":        ev.House,
			"house_slug":   houseSlug,
			"source":       ev.Source,
			"kind":         ev.Kind,
			"device":       ev.Device,
			"name":         ev.Name,
			"message":      ev.Message,
			"action_label": ev.ActionLabel,
			"action_args":  ev.ActionArgs,
			"snapshot":     snapPath,
			"test":         ev.Test,
			"ts":           ev.Timestamp,
		}
		_ = config.SaveCacheJSON("alert.json", alert)
	}

	// If the Omarchy shell plugin is installed, let its rich PopupCard handle display (avoid double popup).
	if home, err := os.UserHomeDir(); err == nil {
		if _, err := os.Stat(filepath.Join(home, ".config", "omarchy", "plugins", "dhh.hctl", "manifest.json")); err == nil {
			return
		}
	}

	// Avoid duplicate notify-send popups when a snapshot update arrives for an already-notified event ID.
	if tracker != nil && !tracker.mark(ev.ID) {
		return
	}

	title := ev.Name
	if ev.House != "" {
		title = fmt.Sprintf("%s · %s", ev.House, ev.Name)
	}
	body := ev.Message
	if body == "" {
		body = fmt.Sprintf("%s (%s)", ev.Device, ev.Kind)
	}

	args := []string{"-a", "hctl", "-u", "critical", "-t", "30000"}
	if snapPath != "" {
		args = append(args, "-i", snapPath)
	}
	if !ev.Test && ev.ActionLabel != "" && len(ev.ActionArgs) > 0 {
		args = append(args, "-A", "action="+ev.ActionLabel)
	}
	if snapPath != "" {
		args = append(args, "-A", "view=View Snapshot")
	}
	args = append(args, "--", title, body)

	out, err := exec.CommandContext(ctx, "notify-send", args...).Output()
	if err != nil {
		return
	}
	chosen := strings.TrimSpace(string(out))
	switch chosen {
	case "action":
		if !ev.Test && len(ev.ActionArgs) > 0 {
			code, err := Exec(ctx, h, ev.ActionArgs)
			if err != nil || code != 0 {
				_ = exec.Command("notify-send", "-a", "hctl", "-u", "normal", "--", title, fmt.Sprintf("Failed: %v", err)).Run()
			} else {
				_ = exec.Command("notify-send", "-a", "hctl", "-u", "normal", "--", title, ev.ActionLabel+" — done").Run()
			}
		}
	case "view":
		if snapPath != "" {
			_ = exec.Command("xdg-open", snapPath).Start()
		}
	}
}

func CompleteUse(prefix string) {
	st := Load()
	cands := []complete.Candidate{{Value: "local", Desc: "Run commands locally on this machine"}}
	for slug, h := range st.Houses {
		cands = append(cands, complete.Candidate{Value: slug, Desc: fmt.Sprintf("%s (%s)", h.Name, h.URL)})
	}
	complete.Print(os.Stdout, prefix, cands)
}
