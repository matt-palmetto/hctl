package player

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"
)

func heos(ctx context.Context, ip, cmd string) (string, error) {
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(ip, "1255"))
	if err != nil {
		return "", err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	deadline, ok := ctx.Deadline()
	if !ok {
		deadline = time.Now().Add(4 * time.Second)
	}
	if err := conn.SetDeadline(deadline); err != nil {
		return "", err
	}
	return heosSession(conn, ip, cmd)
}

type reply struct {
	HEOS struct {
		Command string `json:"command"`
		Result  string `json:"result"`
		Message string `json:"message"`
	} `json:"heos"`
	Players []struct {
		IP  string `json:"ip"`
		PID int64  `json:"pid"`
	} `json:"payload"`
}

func heosSession(conn io.ReadWriter, ip, cmd string) (string, error) {
	dec := json.NewDecoder(io.LimitReader(conn, 128<<10))
	send := func(command string) (reply, error) {
		if _, err := fmt.Fprintf(conn, "heos://%s\r\n", command); err != nil {
			return reply{}, err
		}
		path, _, _ := strings.Cut(command, "?")
		for {
			var r reply
			if err := dec.Decode(&r); err != nil {
				return reply{}, err
			}
			if strings.HasPrefix(r.HEOS.Command, "event/") {
				continue
			}
			if r.HEOS.Command != path || r.HEOS.Result != "success" {
				return reply{}, fmt.Errorf("HEOS rejected %s", path)
			}
			if strings.Contains(r.HEOS.Message, "command under process") {
				continue
			}
			return r, nil
		}
	}
	// A HEOS endpoint can control its entire network. Never pick the first
	// player from get_players or reuse an ID from a previous session.
	list, err := send("player/get_players")
	if err != nil {
		return "", err
	}
	pid := ""
	for _, p := range list.Players {
		if p.IP == ip && p.PID != 0 {
			if pid != "" {
				return "", errors.New("ambiguous HEOS player address")
			}
			pid = strconv.FormatInt(p.PID, 10)
		}
	}
	if pid == "" {
		return "", errors.New("configured IP absent from HEOS players")
	}
	command := "player/get_play_state?pid=" + pid
	switch cmd {
	case "status":
	case "play", "pause", "stop":
		command = "player/set_play_state?pid=" + pid + "&state=" + cmd
	default:
		return "", errors.New("unsupported HEOS action")
	}
	response, err := send(command)
	if err != nil {
		return "", err
	}
	values, err := url.ParseQuery(response.HEOS.Message)
	if err != nil || values.Get("pid") != pid {
		return "", errors.New("unexpected HEOS player in reply")
	}
	state := values.Get("state")
	if cmd == "status" && state == "" {
		return "", errors.New("missing HEOS play state")
	}
	return state, nil
}
