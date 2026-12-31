package server

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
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
	"github.com/dhh/hctl/internal/messana"
	"github.com/dhh/hctl/internal/nest"
	"github.com/dhh/hctl/internal/output"
	"github.com/dhh/hctl/internal/ring"
)

type HousePeer struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

type ServeConfig struct {
	HouseName             string            `json:"house_name"`
	Listen                string            `json:"listen"`
	AuthToken             string            `json:"auth_token"`
	Clients               map[string]string `json:"clients,omitempty"` // named per-device tokens: name -> token
	AllowedTailscaleUsers []string          `json:"allowed_tailscale_users,omitempty"`
	Peers                 []HousePeer       `json:"peers,omitempty"` // optional other house web URLs for switcher
	AlertActions          []AlertAction     `json:"alert_actions,omitempty"`
	Latitude              float64           `json:"latitude,omitempty"`
	Longitude             float64           `json:"longitude,omitempty"`
}

func applyDefaults(cfg *ServeConfig) {
	if cfg.HouseName == "" {
		if h, err := os.Hostname(); err == nil && h != "" {
			cfg.HouseName = h
		} else {
			cfg.HouseName = "Home"
		}
	}
	if cfg.Listen == "" {
		cfg.Listen = "127.0.0.1:8787"
	}
}

// LoadStoredConfig reads serve.json without applying env overrides, returning an error on corrupt JSON.
func LoadStoredConfig() (ServeConfig, bool, error) {
	var cfg ServeConfig
	exists := config.Exists("serve")
	if err := config.LoadOptional("serve", &cfg); err != nil {
		return cfg, exists, fmt.Errorf("load serve.json: %w", err)
	}
	applyDefaults(&cfg)
	return cfg, exists, nil
}

// LoadConfig loads serve.json and applies environment overrides for runtime use.
func LoadConfig() (ServeConfig, error) {
	cfg, _, err := LoadStoredConfig()
	if err != nil {
		return cfg, err
	}
	cfg.Listen = config.EnvOr("HCTL_SERVE_LISTEN", cfg.Listen)
	cfg.AuthToken = config.EnvOr("HCTL_SERVE_TOKEN", cfg.AuthToken)
	return cfg, nil
}

func generateToken() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func Run(ctx context.Context, args []string) error {
	if len(args) > 0 {
		switch args[0] {
		case "-h", "--help", "help":
			printUsage()
			return nil
		case "setup":
			return runSetup()
		case "token", "info":
			return runShowToken()
		case "clients", "client":
			return runClients(args[1:])
		}
	}

	stored, exists, err := LoadStoredConfig()
	if err != nil {
		return err
	}
	changed := false
	generatedToken := false
	if stored.AuthToken == "" {
		stored.AuthToken = generateToken()
		changed = true
		generatedToken = true
	}

	cfg := stored
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--house":
			if i+1 < len(args) {
				stored.HouseName = args[i+1]
				cfg.HouseName = args[i+1]
				changed = true
				i++
			}
		case "--listen":
			if i+1 < len(args) {
				cfg.Listen = args[i+1]
				i++
			}
		}
	}
	if changed || !exists {
		if err := config.Save("serve", stored); err != nil {
			return err
		}
	}
	cfg.Listen = config.EnvOr("HCTL_SERVE_LISTEN", cfg.Listen)
	cfg.AuthToken = config.EnvOr("HCTL_SERVE_TOKEN", cfg.AuthToken)

	store, err := NewStore("")
	if err != nil {
		return err
	}
	timeline, _ := NewTimeline("")
	events := NewEventHub(cfg.HouseName, cfg.AlertActions)
	events.timeline = timeline
	stateHub := NewStateHub("", events)
	events.onSnap = func(source, slug string, jpg []byte) {
		if source == "nest" {
			stateHub.StoreNestSnapshot(slug, jpg)
		}
	}
	hctlBin, _ := os.Executable()
	if hctlBin == "" {
		hctlBin = "hctl"
	}
	execStep := func(cctx context.Context, cmdArgs []string, src string) (string, error) {
		if out, handled, err := stateHub.FastExec(cctx, cmdArgs, src); handled {
			return out, err
		}
		tctx, cancel := context.WithTimeout(cctx, 25*time.Second)
		defer cancel()
		cmd := exec.CommandContext(tctx, hctlBin, append([]string{"--local"}, cmdArgs...)...)
		cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
		cmd.WaitDelay = 3 * time.Second
		cmd.Env = append(os.Environ(), "HCTL_AUDIT_SOURCE="+src)
		buf := &limitedBuffer{limit: 256 * 1024}
		cmd.Stdout = buf
		cmd.Stderr = buf
		err := cmd.Run()
		if err == nil && isMutatingExec(cmdArgs) {
			stateHub.NotifyServiceChanged(cmdArgs[0])
		}
		return strings.TrimSpace(buf.String()), err
	}
	rules, _ := NewRuleEngine("", store, events, stateHub, cfg.Latitude, cfg.Longitude, execStep)
	stateHub.Start(ctx)
	events.StartRingWatcher(ctx)
	events.StartNestWatcher(ctx)
	if rules != nil {
		rules.Start(ctx)
	}
	h := newHandlerFull(cfg, store, events, stateHub, timeline, rules, hctlBin)

	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return ctx },
	}

	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
	}()

	fmt.Printf("hctl hub server (%s)\n", cfg.HouseName)
	fmt.Printf("  Listen:    http://%s\n", cfg.Listen)
	if generatedToken {
		fmt.Printf("  Token:     %s (saved to serve.json)\n", cfg.AuthToken)
	} else {
		fmt.Printf("  Token:     (configured — run 'hctl serve token' to view)\n")
	}
	if tsURL := detectTailscaleServeURL(portOf(cfg.Listen)); tsURL != "" {
		fmt.Printf("  Tailscale: %s\n", tsURL)
	} else {
		p := portOf(cfg.Listen)
		fmt.Printf("  Tailscale: expose with: tailscale serve --bg --https %s %s\n", p, p)
	}

	err = srv.ListenAndServe()
	if errors.Is(err, http.ErrServerClosed) {
		<-shutdownDone
		return nil
	}
	return err
}

func printUsage() {
	fmt.Print(`hctl serve — Tailscale remote exec, event stream & routines hub for this house

Usage:
  hctl serve [flags]                        Start the HTTP hub server
  hctl serve setup                          Configure house name & listen address
  hctl serve token                          Show server auth token and Tailscale setup info
  hctl serve clients [list|add|revoke]      Manage revocable per-device Bearer tokens

Flags:
  --house <name>              House display name (e.g. "Main", "Lakehouse")
  --listen <addr>             Bind address (default 127.0.0.1:8787)
`)
}

func runClients(args []string) error {
	args, asJSON := output.ExtractJSONFlag(args)
	stored, _, err := LoadStoredConfig()
	if err != nil {
		return err
	}
	if stored.Clients == nil {
		stored.Clients = map[string]string{}
	}
	sub := "list"
	if len(args) > 0 {
		sub = args[0]
		args = args[1:]
	}
	switch sub {
	case "list", "ls":
		names := make([]string, 0, len(stored.Clients))
		for k := range stored.Clients {
			names = append(names, k)
		}
		sort.Strings(names)
		if asJSON {
			return output.PrintJSON(os.Stdout, map[string]any{"clients": names})
		}
		if len(names) == 0 {
			fmt.Println("No named client tokens configured (using default auth_token). Add one with: hctl serve clients add <device-name>")
			return nil
		}
		rows := make([][]string, 0, len(names))
		for _, n := range names {
			rows = append(rows, []string{n, "configured"})
		}
		output.Table(os.Stdout, []string{"CLIENT", "TOKEN"}, rows)
		return nil

	case "add", "create":
		if len(args) < 1 {
			return errors.New("usage: hctl serve clients add <device-name>")
		}
		name := output.Slug(args[0])
		if name == "" {
			return fmt.Errorf("invalid client name %q", args[0])
		}
		tok := generateToken()
		stored.Clients[name] = tok
		if err := config.Save("serve", stored); err != nil {
			return err
		}
		port := portOf(stored.Listen)
		tsURL := detectTailscaleServeURL(port)
		if tsURL == "" {
			if dns := tailscaleDNS(); dns != "" {
				tsURL = fmt.Sprintf("https://%s:%s", dns, port)
			}
		}
		return output.PrintJSON(os.Stdout, map[string]string{
			"house":  stored.HouseName,
			"client": name,
			"url":    tsURL,
			"token":  tok,
		})

	case "revoke", "delete", "rm":
		if len(args) < 1 {
			return errors.New("usage: hctl serve clients revoke <device-name>")
		}
		name := output.Slug(args[0])
		if _, ok := stored.Clients[name]; !ok {
			return fmt.Errorf("no client named %q", name)
		}
		delete(stored.Clients, name)
		if err := config.Save("serve", stored); err != nil {
			return err
		}
		if asJSON {
			return output.PrintJSON(os.Stdout, map[string]any{"revoked": name})
		}
		fmt.Printf("Revoked client token %q (restart hctl-serve to take effect).\n", name)
		return nil

	default:
		return fmt.Errorf("unknown clients action %q (use list, add, or revoke)", sub)
	}
}

func runSetup() error {
	cfg, _, err := LoadStoredConfig()
	if err != nil {
		return err
	}
	if cfg.AuthToken == "" {
		cfg.AuthToken = generateToken()
	}
	if cfg.HouseName, err = config.PromptLine("House name", cfg.HouseName); err != nil {
		return err
	}
	if cfg.Listen, err = config.PromptLine("Listen address", cfg.Listen); err != nil {
		return err
	}
	if err := config.Save("serve", cfg); err != nil {
		return err
	}
	fmt.Printf("Saved ~/.config/hctl/serve.json\nRun 'hctl serve token' to print connection details.\n")
	return nil
}

func runShowToken() error {
	stored, exists, err := LoadStoredConfig()
	if err != nil {
		return err
	}
	if stored.AuthToken == "" {
		stored.AuthToken = generateToken()
		if err := config.Save("serve", stored); err != nil {
			return err
		}
	} else if !exists {
		_ = config.Save("serve", stored)
	}
	port := portOf(stored.Listen)
	tsURL := detectTailscaleServeURL(port)
	if tsURL == "" {
		if dns := tailscaleDNS(); dns != "" {
			tsURL = fmt.Sprintf("https://%s:%s", dns, port)
		}
	}
	info := map[string]string{
		"house": stored.HouseName,
		"url":   tsURL,
		"token": stored.AuthToken,
	}
	return output.PrintJSON(os.Stdout, info)
}

func portOf(listen string) string {
	if idx := strings.LastIndex(listen, ":"); idx >= 0 {
		return listen[idx+1:]
	}
	return "8787"
}

func detectTailscaleServeURL(localPort string) string {
	out, err := exec.Command("tailscale", "serve", "status", "--json").Output()
	if err != nil || len(out) == 0 {
		return ""
	}
	var st struct {
		Web map[string]struct {
			Handlers map[string]struct {
				Proxy string `json:"Proxy"`
			} `json:"Handlers"`
		} `json:"Web"`
	}
	if json.Unmarshal(out, &st) != nil {
		return ""
	}
	needle := ":" + localPort
	for hostPort, web := range st.Web {
		for _, h := range web.Handlers {
			if strings.HasSuffix(strings.TrimRight(h.Proxy, "/"), needle) {
				hp := strings.TrimSuffix(hostPort, ":443")
				return "https://" + hp
			}
		}
	}
	return ""
}

func tailscaleDNS() string {
	out, err := exec.Command("tailscale", "status", "--json").Output()
	if err != nil {
		return ""
	}
	var st struct {
		Self struct {
			DNSName string `json:"DNSName"`
		} `json:"Self"`
	}
	if json.Unmarshal(out, &st) != nil {
		return ""
	}
	return strings.TrimSuffix(st.Self.DNSName, ".")
}

func authenticatePrincipal(cfg ServeConfig, got string) (string, bool) {
	if got == "" || (cfg.AuthToken == "" && len(cfg.Clients) == 0) {
		return "", false
	}
	for name, tok := range cfg.Clients {
		if tok != "" && subtle.ConstantTimeCompare([]byte(got), []byte(tok)) == 1 {
			return name, true
		}
	}
	if cfg.AuthToken != "" && subtle.ConstantTimeCompare([]byte(got), []byte(cfg.AuthToken)) == 1 {
		return "default", true
	}
	return "", false
}

func isLoopbackRemote(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	ip := net.ParseIP(strings.TrimSpace(host))
	return ip != nil && ip.IsLoopback()
}

func isAllowedUIHost(hostHeader string) bool {
	h := strings.TrimSpace(hostHeader)
	if h == "" {
		return false
	}
	if host, _, err := net.SplitHostPort(h); err == nil {
		h = host
	}
	h = strings.ToLower(strings.Trim(h, "[]"))
	if h == "localhost" || h == "127.0.0.1" || h == "::1" || strings.HasSuffix(h, ".ts.net") {
		return true
	}
	if ip := net.ParseIP(h); ip != nil && ip.IsLoopback() {
		return true
	}
	return false
}

func checkTailscaleUIRequest(r *http.Request) bool {
	if r.Header.Get("X-Hctl-UI") != "1" {
		return false
	}
	// Reject DNS-rebinding Host headers (only allow loopback or Tailscale MagicDNS hosts).
	if r.Host != "" && !isAllowedUIHost(r.Host) {
		return false
	}
	if sfs := strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")); sfs != "" && sfs != "same-origin" && sfs != "none" {
		return false
	}
	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
		u, err := url.Parse(origin)
		if err != nil || !strings.EqualFold(u.Host, r.Host) {
			return false
		}
	}
	return true
}

func authenticateRequest(cfg ServeConfig, r *http.Request) (principal string, status int) {
	if tok := parseBearerToken(r); tok != "" {
		if p, ok := authenticatePrincipal(cfg, tok); ok {
			return p, http.StatusOK
		}
		return "", http.StatusUnauthorized
	}
	// Trust Tailscale-User-Login only when proxied over loopback (tailscale serve)
	// and explicitly sent by our same-origin web UI (blocks cross-site CSRF & DNS rebinding).
	if login := strings.TrimSpace(r.Header.Get("Tailscale-User-Login")); login != "" && isLoopbackRemote(r.RemoteAddr) {
		if !checkTailscaleUIRequest(r) {
			return "", http.StatusForbidden
		}
		if len(cfg.AllowedTailscaleUsers) > 0 {
			allowed := false
			for _, u := range cfg.AllowedTailscaleUsers {
				if strings.EqualFold(strings.TrimSpace(u), login) {
					allowed = true
					break
				}
			}
			if !allowed {
				return "", http.StatusForbidden
			}
		}
		return "ts:" + login, http.StatusOK
	}
	return "", http.StatusUnauthorized
}

func NewHandler(cfg ServeConfig, store *Store, events *EventHub, hctlBin string) http.Handler {
	return newHandlerFull(cfg, store, events, nil, nil, nil, hctlBin)
}

func newHandlerWithState(cfg ServeConfig, store *Store, events *EventHub, stateHub *StateHub, hctlBin string) http.Handler {
	return newHandlerFull(cfg, store, events, stateHub, nil, nil, hctlBin)
}

func newHandlerFull(cfg ServeConfig, store *Store, events *EventHub, stateHub *StateHub, timeline *Timeline, rules *RuleEngine, hctlBin string) http.Handler {
	mux := http.NewServeMux()
	execSem := make(chan struct{}, 8)
	if events == nil {
		events = NewEventHub(cfg.HouseName, cfg.AlertActions)
	}
	if hctlBin == "" {
		if bin, err := os.Executable(); err == nil {
			hctlBin = bin
		} else {
			hctlBin = "hctl"
		}
	}

	auth := func(next func(w http.ResponseWriter, r *http.Request, principal string)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			principal, status := authenticateRequest(cfg, r)
			if status != http.StatusOK {
				msg := "unauthorized"
				if status == http.StatusForbidden {
					msg = "forbidden: missing same-origin UI header"
				}
				writeJSON(w, status, map[string]string{"error": msg})
				return
			}
			next(w, r, principal)
		}
	}

	mux.Handle("/", newWebHandler())

	mux.HandleFunc("/api/health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})

	mux.HandleFunc("/api/info", auth(func(w http.ResponseWriter, r *http.Request, principal string) {
		writeJSON(w, http.StatusOK, map[string]any{
			"house_name": cfg.HouseName,
			"principal":  principal,
			"routines":   store.RoutineNames(),
			"peers":      cfg.Peers,
			"ts":         time.Now().UTC().Format(time.RFC3339),
		})
	}))

	if ha.IsConfigured() {
		var agenda ha.AgendaCache
		mux.HandleFunc("GET /api/ha/schedules", auth(func(w http.ResponseWriter, r *http.Request, principal string) {
			w.Header().Set("Cache-Control", "no-store")
			a, err := agenda.Read(r.Context(), r.URL.Query().Get("refresh") == "1")
			if err != nil {
				writeJSON(w, http.StatusBadGateway, map[string]string{"error": "Could not load Home Assistant schedules"})
				return
			}
			writeJSON(w, http.StatusOK, a)
		}))
		var monitor ha.Monitor
		mux.HandleFunc("GET /api/ha", auth(func(w http.ResponseWriter, r *http.Request, principal string) {
			w.Header().Set("Cache-Control", "no-store")
			snap, err := monitor.Read(r.Context())
			if err != nil {
				writeJSON(w, http.StatusBadGateway, map[string]string{"error": "Home Assistant unavailable"})
				return
			}
			writeJSON(w, http.StatusOK, snap)
		}))
	}
	var refreshMu sync.Mutex
	var lastManualRefresh time.Time

	mux.HandleFunc("/api/state", auth(func(w http.ResponseWriter, r *http.Request, principal string) {
		if stateHub == nil {
			writeJSON(w, http.StatusOK, HouseState{UpdatedAt: time.Now().UTC().Format(time.RFC3339)})
			return
		}
		if r.URL.Query().Get("refresh") == "1" {
			refreshMu.Lock()
			if time.Since(lastManualRefresh) >= 5*time.Second {
				lastManualRefresh = time.Now()
				go stateHub.refreshFastLAN(context.Background())
				go stateHub.refreshCloud(context.Background())
			}
			refreshMu.Unlock()
		}
		writeJSON(w, http.StatusOK, stateHub.Snapshot())
	}))

	mux.HandleFunc("/api/ui/prefs", auth(func(w http.ResponseWriter, r *http.Request, principal string) {
		type uiPrefs struct {
			RoomOrder []string `json:"room_order,omitempty"`
			FavRooms  []string `json:"fav_rooms,omitempty"`
			PinCams   []string `json:"pin_cams,omitempty"`
		}
		switch r.Method {
		case http.MethodGet:
			var p uiPrefs
			_ = config.LoadOptional("ui-prefs", &p)
			writeJSON(w, http.StatusOK, p)
		case http.MethodPost:
			var p uiPrefs
			if err := json.NewDecoder(io.LimitReader(r.Body, 128*1024)).Decode(&p); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
				return
			}
			if err := config.Save("ui-prefs", p); err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
				return
			}
			writeJSON(w, http.StatusOK, map[string]bool{"saved": true})
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))

	mux.HandleFunc("/api/exec", auth(func(w http.ResponseWriter, r *http.Request, principal string) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			Args []string `json:"args"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 256*1024)).Decode(&req); err != nil || len(req.Args) == 0 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "args array is required"})
			return
		}
		src := "remote:" + principal
		if err := ValidateExecArgs(req.Args, true); err != nil {
			audit.RecordWithSource(src, "hctl", req.Args[0], req.Args[1:], 0, err)
			writeJSON(w, http.StatusForbidden, map[string]string{"error": err.Error()})
			return
		}
		select {
		case execSem <- struct{}{}:
			defer func() { <-execSem }()
		case <-r.Context().Done():
			writeJSON(w, http.StatusRequestTimeout, map[string]string{"error": "request cancelled while waiting for execution slot"})
			return
		}

		// Try zero-subprocess in-process execution first for hot-path Lutron/WiiM writes.
		if stateHub != nil {
			if out, handled, err := stateHub.FastExec(r.Context(), req.Args, src); handled {
				exitCode := 0
				stderrStr := ""
				if err != nil {
					exitCode = 1
					stderrStr = err.Error() + "\n"
				}
				writeJSON(w, http.StatusOK, map[string]any{
					"stdout":    out,
					"stderr":    stderrStr,
					"exit_code": exitCode,
				})
				return
			}
		}

		timeout := 30 * time.Second
		if req.Args[0] == "inventory" || req.Args[0] == "discover" {
			timeout = 60 * time.Second
		}
		cctx, cancel := context.WithTimeout(r.Context(), timeout)
		defer cancel()
		cmd := exec.CommandContext(cctx, hctlBin, append([]string{"--local"}, req.Args...)...)
		cmd.Cancel = func() error {
			return cmd.Process.Signal(syscall.SIGTERM)
		}
		cmd.WaitDelay = 3 * time.Second
		cmd.Env = append(os.Environ(), "HCTL_AUDIT_SOURCE="+src)
		outBuf := &limitedBuffer{limit: 2 * 1024 * 1024}
		errBuf := &limitedBuffer{limit: 512 * 1024}
		cmd.Stdout = outBuf
		cmd.Stderr = errBuf
		runErr := cmd.Run()
		exitCode := 0
		stderrStr := errBuf.String()
		if runErr != nil {
			exitCode = 1
			if errors.Is(cctx.Err(), context.DeadlineExceeded) {
				if stderrStr != "" {
					stderrStr += "\n"
				}
				stderrStr += fmt.Sprintf("error: command timed out after %s\n", timeout)
			} else if ee, ok := runErr.(*exec.ExitError); ok {
				exitCode = ee.ExitCode()
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"stdout":    outBuf.String(),
			"stderr":    stderrStr,
			"exit_code": exitCode,
		})
		if exitCode == 0 && stateHub != nil && isMutatingExec(req.Args) {
			stateHub.NotifyServiceChanged(req.Args[0])
		}
	}))

	mux.HandleFunc("/api/events", auth(func(w http.ResponseWriter, r *http.Request, principal string) {
		flusher, ok := w.(http.Flusher)
		if !ok {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "streaming unsupported"})
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprintf(w, ": connected to %s\n\n", cfg.HouseName)
		flusher.Flush()

		ch, unsub := events.Subscribe()
		defer unsub()

		if lastID := strings.TrimSpace(r.Header.Get("Last-Event-ID")); lastID != "" {
			for _, missed := range events.EventsAfter(lastID) {
				if writeSSE(w, flusher, missed) != nil {
					return
				}
			}
		}

		hb := time.NewTicker(25 * time.Second)
		defer hb.Stop()
		for {
			select {
			case <-r.Context().Done():
				return
			case <-hb.C:
				_, _ = fmt.Fprint(w, ": ping\n\n")
				flusher.Flush()
			case ev := <-ch:
				if writeSSE(w, flusher, ev) != nil {
					return
				}
			}
		}
	}))

	mux.HandleFunc("/api/events/test", auth(func(w http.ResponseWriter, r *http.Request, principal string) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		withAction := r.URL.Query().Get("with_action") == "1" || r.URL.Query().Get("with_action") == "true"
		ev := events.TriggerTestDoorbell(r.Context(), r.URL.Query().Get("device"), withAction)
		writeJSON(w, http.StatusOK, ev)
	}))

	mux.HandleFunc("/api/snapshot/", auth(func(w http.ResponseWriter, r *http.Request, principal string) {
		id := filepath.Base(strings.TrimPrefix(r.URL.Path, "/api/snapshot/"))
		jpg, ok := events.GetSnapshot(id)
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "image/jpeg")
		w.Header().Set("Cache-Control", "private, max-age=300")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(jpg)
	}))

	mux.HandleFunc("/api/ring/snapshot", auth(func(w http.ResponseWriter, r *http.Request, principal string) {
		start := time.Now()
		q := r.URL.Query().Get("device")
		dev, jpg, err := ring.FetchSnapshotBytes(r.Context(), q)
		audit.RecordWithSource("api:"+principal, "hctl", "ring", []string{"snapshot", q}, time.Since(start), err)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
			return
		}
		w.Header().Set("Content-Type", "image/jpeg")
		w.Header().Set("X-Ring-Device", dev.Slug)
		w.Header().Set("X-Ring-Name", dev.Name)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(jpg)
	}))

	mux.HandleFunc("/api/nest/snapshot", auth(func(w http.ResponseWriter, r *http.Request, principal string) {
		if stateHub != nil {
			stateHub.MarkNestInteractive()
		}
		start := time.Now()
		q := r.URL.Query().Get("device")
		dev, jpg, err := nest.CaptureLiveSnapshot(r.Context(), q)
		audit.RecordWithSource("api:"+principal, "hctl", "nest", []string{"snapshot", q}, time.Since(start), err)
		if err != nil {
			if errors.Is(err, nest.ErrCameraOff) {
				if stateHub != nil {
					stateHub.MarkNestCameraOff(q)
				}
				writeJSON(w, http.StatusConflict, map[string]string{"error": "Camera is turned off", "code": "camera_off"})
				return
			}
			if errors.Is(err, nest.ErrRateLimited) {
				writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "Google Nest rate limit reached", "code": "rate_limited"})
				return
			}
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
			return
		}
		if stateHub != nil {
			stateHub.StoreNestSnapshot(dev.Slug, jpg)
		}
		w.Header().Set("Content-Type", "image/jpeg")
		w.Header().Set("X-Nest-Device", dev.Slug)
		w.Header().Set("X-Nest-Name", dev.Name)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(jpg)
	}))

	mux.HandleFunc("/api/nest/cached", auth(func(w http.ResponseWriter, r *http.Request, principal string) {
		if stateHub == nil {
			http.NotFound(w, r)
			return
		}
		slug := strings.TrimSpace(r.URL.Query().Get("device"))
		jpg, ts, ok := stateHub.GetNestSnapshot(slug)
		if !ok || len(jpg) == 0 {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "image/jpeg")
		w.Header().Set("Cache-Control", "private, max-age=15")
		w.Header().Set("X-Snapshot-Time", ts)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(jpg)
	}))

	mux.HandleFunc("/api/nest/webrtc", auth(func(w http.ResponseWriter, r *http.Request, principal string) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			Device   string `json:"device"`
			OfferSDP string `json:"offer_sdp"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 256*1024)).Decode(&req); err != nil || strings.TrimSpace(req.OfferSDP) == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "device and offer_sdp are required"})
			return
		}
		if stateHub != nil {
			stateHub.MarkNestInteractive()
		}
		start := time.Now()
		stream, err := nest.GenerateWebRTCStream(r.Context(), req.Device, req.OfferSDP)
		audit.RecordWithSource("api:"+principal, "hctl", "nest", []string{"webrtc", req.Device}, time.Since(start), err)
		if err != nil {
			if errors.Is(err, nest.ErrCameraOff) {
				if stateHub != nil {
					stateHub.MarkNestCameraOff(req.Device)
				}
				writeJSON(w, http.StatusConflict, map[string]string{"error": "Camera is turned off", "code": "camera_off"})
				return
			}
			if errors.Is(err, nest.ErrRateLimited) {
				writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "Google Nest rate limit — retrying shortly", "code": "rate_limited"})
				return
			}
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, stream)
	}))

	mux.HandleFunc("/api/nest/webrtc/extend", auth(func(w http.ResponseWriter, r *http.Request, principal string) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			Device         string `json:"device"`
			MediaSessionID string `json:"media_session_id"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 64*1024)).Decode(&req); err != nil || req.MediaSessionID == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "device and media_session_id are required"})
			return
		}
		stream, err := nest.ExtendWebRTCStream(r.Context(), req.Device, req.MediaSessionID)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, stream)
	}))

	mux.HandleFunc("/api/nest/webrtc/stop", auth(func(w http.ResponseWriter, r *http.Request, principal string) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			Device         string `json:"device"`
			MediaSessionID string `json:"media_session_id"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 64*1024)).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
			return
		}
		_ = nest.StopWebRTCStream(r.Context(), req.Device, req.MediaSessionID)
		writeJSON(w, http.StatusOK, map[string]bool{"stopped": true})
	}))

	type histCacheEntry struct {
		resp *messana.HistoryResponse
		at   time.Time
	}
	var histMu sync.Mutex
	histCache := map[string]histCacheEntry{}

	mux.HandleFunc("/api/messana/history", auth(func(w http.ResponseWriter, r *http.Request, principal string) {
		rangeStr := r.URL.Query().Get("range")
		if rangeStr == "" {
			rangeStr = "24h"
		}
		var zones []string
		for _, q := range []string{r.URL.Query().Get("zones"), r.URL.Query().Get("zone")} {
			for _, part := range strings.Split(q, ",") {
				if p := strings.TrimSpace(part); p != "" {
					zones = append(zones, p)
				}
			}
		}
		if strings.EqualFold(r.URL.Query().Get("format"), "csv") {
			_, label := messana.ParseHistoryRange(rangeStr)
			w.Header().Set("Content-Type", "text/csv; charset=utf-8")
			w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"messana-history-%s.csv\"", label))
			w.WriteHeader(http.StatusOK)
			_ = messana.WriteHistoryCSV(r.Context(), w, zones, rangeStr)
			return
		}
		cacheKey := rangeStr + "|" + strings.Join(zones, ",")
		if r.URL.Query().Get("refresh") != "1" {
			histMu.Lock()
			if ce, ok := histCache[cacheKey]; ok && time.Since(ce.at) < 60*time.Second {
				histMu.Unlock()
				writeJSON(w, http.StatusOK, ce.resp)
				return
			}
			histMu.Unlock()
		}
		resp, err := messana.QueryHistory(r.Context(), zones, rangeStr, 220)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
			return
		}
		histMu.Lock()
		histCache[cacheKey] = histCacheEntry{resp: resp, at: time.Now()}
		histMu.Unlock()
		writeJSON(w, http.StatusOK, resp)
	}))

	mux.HandleFunc("/api/audit", auth(func(w http.ResponseWriter, r *http.Request, principal string) {
		limit := 50
		if raw := r.URL.Query().Get("limit"); raw != "" {
			if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 500 {
				limit = n
			}
		}
		entries, err := audit.ReadRecent(limit, r.URL.Query().Get("service"), r.URL.Query().Get("source"))
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		if entries == nil {
			entries = []audit.Entry{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"entries": entries})
	}))

	mux.HandleFunc("/api/routines", auth(func(w http.ResponseWriter, r *http.Request, principal string) {
		switch r.Method {
		case http.MethodGet:
			list := store.ListRoutines()
			if list == nil {
				list = []Routine{}
			}
			revisions := make(map[string]string, len(list))
			for _, rt := range list {
				revisions[rt.Slug] = rt.revision()
			}
			writeJSON(w, http.StatusOK, map[string]any{"routines": list, "revisions": revisions})
		case http.MethodPost:
			var req Routine
			if err := json.NewDecoder(io.LimitReader(r.Body, 256*1024)).Decode(&req); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
				return
			}
			err := store.saveRoutine(req, r.Header.Get("If-Match"), r.Header.Get("If-None-Match") == "*")
			audit.RecordWithSource("api:"+principal, "hctl", "routines", []string{"save", req.Name}, 0, err)
			if errors.Is(err, errRoutineChanged) {
				writeJSON(w, http.StatusPreconditionFailed, map[string]string{"error": err.Error()})
				return
			}
			if err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"saved": true, "routines": store.RoutineNames()})
		case http.MethodDelete:
			name := r.URL.Query().Get("name")
			ok, err := store.deleteRoutine(name, r.Header.Get("If-Match"))
			audit.RecordWithSource("api:"+principal, "hctl", "routines", []string{"delete", name}, 0, err)
			if errors.Is(err, errRoutineChanged) {
				writeJSON(w, http.StatusPreconditionFailed, map[string]string{"error": err.Error()})
				return
			}
			if err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"deleted": ok, "routines": store.RoutineNames()})
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))

	mux.HandleFunc("/api/routines/run", auth(func(w http.ResponseWriter, r *http.Request, principal string) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			Name string `json:"name"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 64*1024)).Decode(&req); err != nil || strings.TrimSpace(req.Name) == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "routine name is required"})
			return
		}
		rt, ok := store.GetRoutine(req.Name)
		if !ok {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "routine not found"})
			return
		}
		if rev := r.Header.Get("If-Match"); rev != "" && rev != rt.revision() {
			writeJSON(w, http.StatusPreconditionFailed, map[string]string{"error": errRoutineChanged.Error()})
			return
		}
		cctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		src := "routine:" + principal
		var execFn func(context.Context, []string) (string, error)
		if stateHub != nil {
			execFn = func(sctx context.Context, args []string) (string, error) {
				if out, handled, err := stateHub.FastExec(sctx, args, src); handled {
					return out, err
				}
				tctx, tcancel := context.WithTimeout(sctx, 20*time.Second)
				defer tcancel()
				cmd := exec.CommandContext(tctx, hctlBin, append([]string{"--local"}, args...)...)
				cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
				cmd.WaitDelay = 3 * time.Second
				cmd.Env = append(os.Environ(), "HCTL_AUDIT_SOURCE="+src)
				buf := &limitedBuffer{limit: 256 * 1024}
				cmd.Stdout = buf
				cmd.Stderr = buf
				err := cmd.Run()
				if err == nil && isMutatingExec(args) {
					stateHub.NotifyServiceChanged(args[0])
				}
				return strings.TrimSpace(buf.String()), err
			}
		}
		res := RunRoutine(cctx, rt, src, execFn)
		writeJSON(w, http.StatusOK, res)
	}))

	mux.HandleFunc("/api/routines/capture", auth(func(w http.ResponseWriter, r *http.Request, principal string) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			Name          string   `json:"name"`
			Rooms         []string `json:"rooms,omitempty"`
			IncludeShades bool     `json:"include_shades,omitempty"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 64*1024)).Decode(&req); err != nil || strings.TrimSpace(req.Name) == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "routine name is required"})
			return
		}
		steps, err := CaptureRoutineSteps(r.Context(), stateHub, req.Rooms, req.IncludeShades)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		rt := Routine{Name: req.Name, Steps: steps}
		if err := store.SaveRoutine(rt); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		audit.RecordWithSource("api:"+principal, "hctl", "routines", []string{"capture", req.Name}, 0, nil)
		writeJSON(w, http.StatusOK, map[string]any{"saved": true, "steps": len(steps), "routines": store.ListRoutines()})
	}))

	mux.HandleFunc("/api/timeline", auth(func(w http.ResponseWriter, r *http.Request, principal string) {
		limit := 30
		if raw := r.URL.Query().Get("limit"); raw != "" {
			if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 100 {
				limit = n
			}
		}
		var entries []TimelineEntry
		if timeline != nil {
			entries = timeline.List(limit)
		} else {
			entries = []TimelineEntry{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"entries": entries})
	}))

	mux.HandleFunc("/api/timeline/image/", auth(func(w http.ResponseWriter, r *http.Request, principal string) {
		id := filepath.Base(strings.TrimPrefix(r.URL.Path, "/api/timeline/image/"))
		jpg, ok := timeline.ReadImage(id)
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "image/jpeg")
		w.Header().Set("Cache-Control", "private, max-age=3600")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(jpg)
	}))

	mux.HandleFunc("/api/rules", auth(func(w http.ResponseWriter, r *http.Request, principal string) {
		if rules == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "rules engine unavailable"})
			return
		}
		switch r.Method {
		case http.MethodGet:
			sunriseStr, sunsetStr := "", ""
			if rules.lat != 0 || rules.lon != 0 {
				if sr, ss, ok := SolarTimes(time.Now(), rules.lat, rules.lon); ok {
					sunriseStr = sr.Format("15:04")
					sunsetStr = ss.Format("15:04")
				}
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"rules":      rules.List(),
				"local_time": time.Now(),
				"sunrise":    sunriseStr,
				"sunset":     sunsetStr,
			})
		case http.MethodPost:
			var req Rule
			if err := json.NewDecoder(io.LimitReader(r.Body, 128*1024)).Decode(&req); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
				return
			}
			if err := rules.save(req, r.Header.Get("If-None-Match") == "*"); err != nil {
				if errors.Is(err, errRuleExists) {
					writeJSON(w, http.StatusPreconditionFailed, map[string]string{"error": err.Error()})
					return
				}
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
			audit.RecordWithSource("api:"+principal, "hctl", "rules", []string{"save", req.Name}, 0, nil)
			writeJSON(w, http.StatusOK, map[string]any{"saved": true, "rules": rules.List()})
		case http.MethodDelete:
			name := r.URL.Query().Get("name")
			ok, err := rules.Delete(name)
			if err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"deleted": ok, "rules": rules.List()})
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))

	mux.HandleFunc("/api/rules/toggle", auth(func(w http.ResponseWriter, r *http.Request, principal string) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if rules == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "rules engine unavailable"})
			return
		}
		var req struct {
			Name    string `json:"name"`
			Enabled bool   `json:"enabled"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&req); err != nil || req.Name == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name is required"})
			return
		}
		ok, err := rules.SetEnabled(req.Name, req.Enabled)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		if !ok {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "rule not found"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "rules": rules.List()})
	}))

	mux.HandleFunc("/api/rules/test", auth(func(w http.ResponseWriter, r *http.Request, principal string) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if rules == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "rules engine unavailable"})
			return
		}
		var req struct {
			Name string `json:"name"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&req); err != nil || req.Name == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name is required"})
			return
		}
		rule, ok := rules.FireBySlug(r.Context(), req.Name)
		if !ok {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "rule not found"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"fired": rule.Name})
	}))

	return mux
}

func isMutatingExec(args []string) bool {
	if len(args) < 2 {
		return false
	}
	switch strings.ToLower(args[1]) {
	case "status", "list", "ls", "rooms", "devices", "lights", "shades", "ccos", "keypads", "groups", "schedules", "macrozones", "equipment", "history", "activity", "raw", "help", "--help", "-h":
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
