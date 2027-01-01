package player

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
)

// Never route local player traffic via an environment proxy or follow a
// redirect to an address other than the configured device.
var localHTTP = &http.Client{
	Transport:     &http.Transport{MaxResponseHeaderBytes: 32 << 10},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func request(req *http.Request, dst any) error {
	res, err := localHTTP.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return fmt.Errorf("player returned HTTP %d", res.StatusCode)
	}
	if dst == nil {
		return nil
	}
	return xml.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(dst)
}

func roku(ctx context.Context, ip, cmd string) (string, error) {
	return rokuAt(ctx, "http://"+net.JoinHostPort(ip, "8060"), cmd)
}

func rokuAt(ctx context.Context, origin, cmd string) (string, error) {
	if cmd == "status" {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, origin+"/query/active-app", nil)
		if err != nil {
			return "", err
		}
		var active struct {
			XMLName xml.Name `xml:"active-app"`
			App     string   `xml:"app"`
		}
		if err := request(req, &active); err != nil {
			return "", err
		}
		if strings.TrimSpace(active.App) == "" {
			return "", errors.New("no active Roku app")
		}
		return strings.TrimSpace(active.App), nil
	}
	key := map[string]string{"toggle": "Play", "home": "Home", "back": "Back", "up": "Up", "down": "Down", "left": "Left", "right": "Right", "select": "Select"}[cmd]
	if key == "" {
		return "", errors.New("unsupported Roku key")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, origin+"/keypress/"+key, nil)
	if err != nil {
		return "", err
	}
	return "", request(req, nil)
}

func sonos(ctx context.Context, ip, cmd string) (string, error) {
	return sonosAt(ctx, "http://"+net.JoinHostPort(ip, "1400"), cmd)
}

func sonosAt(ctx context.Context, origin, cmd string) (string, error) {
	const service = "urn:schemas-upnp-org:service:AVTransport:1"
	action := map[string]string{"status": "GetTransportInfo", "play": "Play", "pause": "Pause", "next": "Next", "prev": "Previous"}[cmd]
	if action == "" {
		return "", errors.New("unsupported Sonos action")
	}
	speed := ""
	if action == "Play" {
		speed = "<Speed>1</Speed>"
	}
	body := fmt.Sprintf(`<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/"><s:Body><u:%[1]s xmlns:u="%[2]s"><InstanceID>0</InstanceID>%[3]s</u:%[1]s></s:Body></s:Envelope>`, action, service, speed)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, origin+"/MediaRenderer/AVTransport/Control", strings.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", `text/xml; charset="utf-8"`)
	req.Header.Set("SOAPACTION", `"`+service+"#"+action+`"`)
	var envelope struct {
		XMLName xml.Name `xml:"Envelope"`
		Body    struct {
			Response struct {
				XMLName xml.Name
				State   string `xml:"CurrentTransportState"`
			} `xml:",any"`
		} `xml:"Body"`
	}
	if err := request(req, &envelope); err != nil {
		return "", err
	}
	reply := envelope.Body.Response
	if reply.XMLName.Local != action+"Response" || (cmd == "status" && reply.State == "") {
		return "", errors.New("unexpected Sonos transport response")
	}
	return strings.ToLower(reply.State), nil
}
