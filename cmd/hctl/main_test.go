package main

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Exercise the actual dispatch boundary with a harmless local command.
func TestBrokenRemotesRequireExplicitLocal(t *testing.T) {
	if os.Getenv("HCTL_TEST_DISPATCH") == "1" {
		os.Args = append([]string{"hctl"}, os.Args[3:]...)
		main()
		os.Exit(0)
	}

	dir := t.TempDir()
	t.Setenv("HCTL_CONFIG_DIR", dir)
	t.Setenv("HCTL_CACHE_DIR", dir)
	t.Setenv("HCTL_REMOTE", "")
	if err := os.WriteFile(filepath.Join(dir, "remotes.json"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) ([]byte, error) {
		cmd := exec.Command(os.Args[0], append([]string{"-test.run=^TestBrokenRemotesRequireExplicitLocal$", "--"}, args...)...)
		cmd.Env = append(os.Environ(), "HCTL_TEST_DISPATCH=1")
		return cmd.CombinedOutput()
	}

	out, err := run("status", "--json")
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 {
		t.Fatalf("expected dispatch to stop with exit 1, got %v: %s", err, out)
	}
	var result struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(out, &result) != nil || !strings.Contains(result.Error, "remotes.json") {
		t.Fatalf("expected JSON configuration error, got %s", out)
	}

	out, err = run("--local", "status", "--json")
	if err != nil || !json.Valid(out) {
		t.Fatalf("explicit local status failed: %v: %s", err, out)
	}
}
