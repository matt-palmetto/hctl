package server

import (
	"bytes"
	"errors"
	"fmt"
	"strings"

	"github.com/dhh/hctl/internal/ha"
	"github.com/dhh/hctl/internal/output"
)

// allowedRemoteServices is the strict allowlist of smart-home services permitted via /api/exec and routines.
var allowedRemoteServices = map[string]bool{
	"lutron": true, "pool": true, "wiim": true, "messana": true,
	"august": true, "ring": true, "nest": true, "c4": true, "lgtv": true, "atv": true, "adt": true, "unifi": true,
	"garage": true, "locks": true, "ha": true, "awair": true, "kef": true, "avr": true,
	"roku": true, "sonos": true, "heos": true,
}

var allowedRemoteInfoCmds = map[string]bool{
	"inventory": true, "discover": true, "status": true, "services": true,
	"audit": true, "routines": true, "rules": true, "doctor": true, "version": true,
}

var forbiddenSubcmds = map[string]bool{
	"login": true, "pair": true, "setup": true, "watch": true, "raw": true,
}

// ValidateExecArgs enforces a strict allowlist for commands executed via /api/exec or routines.
func ValidateExecArgs(args []string, allowCompletion bool) error {
	if len(args) == 0 {
		return errors.New("empty hctl args")
	}
	for _, a := range args {
		low := strings.ToLower(a)
		if low == "-o" || low == "--out" || strings.HasPrefix(low, "--out=") ||
			low == "-d" || low == "--dir" || strings.HasPrefix(low, "--dir=") ||
			low == "--local" || low == "--house" || a == "-H" || strings.HasPrefix(low, "--house=") {
			return fmt.Errorf("flag %q is not allowed over remote execution", a)
		}
		if strings.ContainsAny(a, "\r\n\x00") {
			return errors.New("argument contains control characters")
		}
	}
	// Strip JSON flags before checking command/subcommand so "-j login" cannot bypass policy.
	clean, _ := output.ExtractJSONFlag(args)
	if len(clean) == 0 {
		return errors.New("empty hctl args")
	}
	cmd := strings.ToLower(strings.TrimSpace(clean[0]))
	if allowCompletion && cmd == "__complete" {
		return nil
	}
	if !allowedRemoteServices[cmd] && !allowedRemoteInfoCmds[cmd] {
		return fmt.Errorf("command %q is not allowed over remote execution", clean[0])
	}
	if len(clean) > 1 {
		sub := strings.ToLower(strings.TrimSpace(clean[1]))
		if allowedRemoteServices[cmd] && strings.HasPrefix(sub, "-") && sub != "-h" && sub != "--help" {
			return fmt.Errorf("flag %q cannot precede service subcommand", clean[1])
		}
		if forbiddenSubcmds[sub] {
			return fmt.Errorf("subcommand %q cannot be run over remote execution", clean[1])
		}
		// Rules and routines share this check. Recheck the live devices on dispatch.
		if cmd == "ha" && sub == "apply" {
			return ha.ValidateScene(clean[2:])
		}
		// Prevent remote callers from registering arbitrary LAN IPs on local-only services (SSRF).
		if (sub == "add" || sub == "remove" || sub == "rm") && cmd != "rules" {
			return fmt.Errorf("subcommand %q cannot be run over remote execution for %s", clean[1], cmd)
		}
	}
	return nil
}

// IsPhysicalEntryAction returns true for commands that unlock doors, open gates/garage doors, or disarm alarms.
func IsPhysicalEntryAction(args []string) bool {
	clean, _ := output.ExtractJSONFlag(args)
	if len(clean) < 2 {
		return false
	}
	svc := strings.ToLower(strings.TrimSpace(clean[0]))
	sub := strings.ToLower(strings.TrimSpace(clean[1]))
	switch svc {
	case "garage", "locks":
		return sub == "open" || sub == "close" || sub == "lock" || sub == "unlock"
	case "ha":
		// Even a scene or switch can indirectly operate a physical entry.
		return sub == "apply" || sub == "run" || sub == "on" || sub == "off"
	case "august":
		return sub == "unlock" || sub == "unlatch"
	case "ring":
		if sub == "open" || sub == "unlock" {
			return true
		}
		if sub == "mode" {
			for _, a := range clean[2:] {
				if strings.EqualFold(strings.TrimSpace(a), "disarmed") {
					return true
				}
			}
		}
	case "lutron":
		return sub == "cco" || sub == "door"
	case "adt":
		return sub == "disarm" || sub == "off"
	}
	return false
}

type limitedBuffer struct {
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	origLen := len(p)
	if l.limit > 0 {
		rem := l.limit - l.buf.Len()
		if rem <= 0 {
			l.truncated = true
			return origLen, nil
		}
		if len(p) > rem {
			p = p[:rem]
			l.truncated = true
		}
	}
	_, _ = l.buf.Write(p)
	return origLen, nil
}

func (l *limitedBuffer) String() string {
	s := l.buf.String()
	if l.truncated {
		s += "\n...(output truncated)"
	}
	return s
}
