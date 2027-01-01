package player

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestExactRegistration(t *testing.T) {
	t.Setenv("HCTL_CONFIG_DIR", t.TempDir())
	run := func(args ...string) error { return Sonos.run(t.Context(), args, io.Discard) }
	for _, ip := range []string{"", "localhost", "127.0.0.1", "::1", "10.0.0.1:90", "169.254.1.2", "192.0.2.3", "10.0.0.1/path"} {
		if run("add", "Office", ip) == nil {
			t.Fatalf("accepted %q", ip)
		}
	}
	if err := run("add", "Office Left", "10.0.0.2"); err != nil {
		t.Fatal(err)
	}
	if run("add", "office-left", "10.0.0.4") == nil || run("play", "office") == nil || run("pause", "all") == nil {
		t.Fatal("ambiguous target")
	}
	if run("raw", "office-left") == nil || run("play", "office-left", "extra") == nil {
		t.Fatal("unexpected command")
	}
	if !Sonos.IsConfigured() || Roku.IsConfigured() {
		t.Fatal("service config leaked")
	}
	var out bytes.Buffer
	if err := Sonos.run(t.Context(), []string{"list", "--json"}, &out); err != nil || !strings.Contains(out.String(), `"office-left"`) {
		t.Fatalf("list: %s %v", out.String(), err)
	}
	if err := run("remove", "office-left"); err != nil || Sonos.IsConfigured() {
		t.Fatalf("remove: %v", err)
	}
}

func TestRoku(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /query/active-app":
			io.WriteString(w, `<active-app><app id="42">A &amp; B</app></active-app>`)
		case "POST /keypress/Play":
			w.WriteHeader(200)
		case "POST /keypress/Home":
			http.Redirect(w, r, "/forbidden", 307)
		default:
			t.Errorf("unexpected request %s", r.URL)
		}
	}))
	defer srv.Close()
	app, err := rokuAt(t.Context(), srv.URL, "status")
	if err != nil || app != "A & B" {
		t.Fatalf("%q %v", app, err)
	}
	if _, err := rokuAt(t.Context(), srv.URL, "toggle"); err != nil {
		t.Fatal(err)
	}
	for _, cmd := range []string{"home", "play", "../launch"} {
		if _, err := rokuAt(t.Context(), srv.URL, cmd); err == nil {
			t.Errorf("accepted %q", cmd)
		}
	}
}

func TestSonos(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.Method != "POST" || r.URL.Path != "/MediaRenderer/AVTransport/Control" || !bytes.Contains(body, []byte("<InstanceID>0</InstanceID>")) {
			t.Error("invalid transport request")
		}
		const prefix = `"urn:schemas-upnp-org:service:AVTransport:1#`
		var reply string
		switch r.Header.Get("SOAPAction") {
		case prefix + `GetTransportInfo"`:
			reply = `<u:GetTransportInfoResponse><CurrentTransportState>PLAYING</CurrentTransportState></u:GetTransportInfoResponse>`
		case prefix + `Play"`:
			if !bytes.Contains(body, []byte("<Speed>1</Speed>")) {
				t.Error("missing speed")
			}
			reply = `<u:PlayResponse/>`
		case prefix + `Pause"`:
			reply = `<s:Fault/>`
		default:
			t.Errorf("unexpected action %q", r.Header.Get("SOAPAction"))
		}
		io.WriteString(w, `<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" xmlns:u="urn:schemas-upnp-org:service:AVTransport:1"><s:Body>`+reply+`</s:Body></s:Envelope>`)
	}))
	defer srv.Close()
	if state, err := sonosAt(t.Context(), srv.URL, "status"); err != nil || state != "playing" {
		t.Fatalf("%q %v", state, err)
	}
	if _, err := sonosAt(t.Context(), srv.URL, "play"); err != nil {
		t.Fatal(err)
	}
	if _, err := sonosAt(t.Context(), srv.URL, "pause"); err == nil {
		t.Error("accepted SOAP fault")
	}
}

func TestHEOS(t *testing.T) {
	const players = `{"heos":{"command":"player/get_players","result":"success"},"payload":[{"ip":"10.0.0.1","pid":42},{"ip":"10.0.0.2","pid":-7}]}`
	const first = "heos://player/get_players\r\n"
	for _, tc := range []struct {
		cmd, ip, reply, request string
		ok                      bool
	}{
		{"status", "10.0.0.2", `{"heos":{"command":"event/player_state_changed"}}{"heos":{"command":"player/get_play_state","result":"success","message":"pid=-7&state=play"}}`, "heos://player/get_play_state?pid=-7\r\n", true},
		{"pause", "10.0.0.2", `{"heos":{"command":"player/set_play_state","result":"success","message":"pid=-7&state=pause"}}`, "heos://player/set_play_state?pid=-7&state=pause\r\n", true},
		{"pause", "10.0.0.3", "", "", false},
		{"status", "10.0.0.2", `{"heos":{"command":"player/get_play_state","result":"success","message":"pid=42&state=play"}}`, "heos://player/get_play_state?pid=-7\r\n", false},
		{"play", "10.0.0.2", `{"heos":{"command":"player/set_play_state","result":"fail"}}`, "heos://player/set_play_state?pid=-7&state=play\r\n", false},
	} {
		var sent bytes.Buffer
		stream := struct {
			io.Reader
			io.Writer
		}{strings.NewReader(players + tc.reply), &sent}
		state, err := heosSession(stream, tc.ip, tc.cmd)
		if (err == nil) != tc.ok || sent.String() != first+tc.request || (tc.ok && tc.cmd == "status" && state != "play") {
			t.Errorf("%s: %q %q %v", tc.cmd, sent.String(), state, err)
		}
	}
}
