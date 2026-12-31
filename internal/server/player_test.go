package server

import "testing"

func TestLocalPlayerRegistrationOnly(t *testing.T) {
	for _, svc := range []string{"roku", "sonos", "heos"} {
		if err := ValidateExecArgs([]string{svc, "status", "studio", "--json"}, false); err != nil {
			t.Error(err)
		}
		for _, args := range [][]string{
			{svc, "add", "studio", "10.0.0.5"},
			{svc, "--json", "add", "studio", "10.0.0.5"},
			{svc, "remove", "studio"},
		} {
			if ValidateExecArgs(args, false) == nil {
				t.Errorf("accepted remote registration change %q", args)
			}
		}
	}
}
