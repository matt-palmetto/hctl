package remote

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPublicViewRedactsTokens(t *testing.T) {
	st := Store{
		Active: "home",
		Houses: map[string]House{
			"home": {Name: "Home", URL: "https://hub.ts.net:8787", Token: "super-secret-bearer"},
		},
	}
	b, err := json.Marshal(PublicView(st))
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	if strings.Contains(s, "super-secret-bearer") {
		t.Fatalf("PublicView leaked token in JSON: %s", s)
	}
	if !strings.Contains(s, `"has_token":true`) {
		t.Fatalf("PublicView missing has_token: %s", s)
	}
}

func TestResolveHouse(t *testing.T) {
	const saved = `{"active":"home","houses":{
		"home":{"url":"https://home"},
		"other":{"name":"Lake House","url":"https://lake"}
	}}`
	const envURL = "https://env/"
	t.Setenv("HCTL_HOUSE", "Office")
	for _, tc := range []struct {
		name, file, env, query string
		wantURL, wantSlug      string
		wantErr                string
	}{
		{"first run", "", "", "", "", "", ""},
		{"local selected", `{"houses":{"home":{"url":"https://home"}}}`, "", "", "", "", ""},
		{"saved selection", saved, "", "", "https://home", "home", ""},
		{"environment overrides saved", saved, envURL, "", "https://env", "office", ""},
		{"environment independent of file", "{", envURL, "", "https://env", "office", ""},
		{"explicit slug overrides environment", saved, envURL, "other", "https://lake", "other", ""},
		{"explicit name", saved, "", "lake house", "https://lake", "other", ""},
		{"unknown explicit house", saved, envURL, "missing", "", "", "unknown house"},
		{"malformed file", "{", "", "", "", "", "load remotes.json"},
		{"stale selection", `{"active":"gone"}`, "", "", "", "", "unknown active house"},
		{"missing URL", `{"active":"home","houses":{"home":{}}}`, "", "", "", "", "no hub URL"},
		{"blank explicit URL", `{"houses":{"home":{"url":" "}}}`, "", "home", "", "", "no hub URL"},
		{"empty normalized URL", saved, "/", "", "", "", "no hub URL"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("HCTL_CONFIG_DIR", dir)
			t.Setenv("HCTL_REMOTE", tc.env)
			if tc.file != "" {
				if err := os.WriteFile(filepath.Join(dir, "remotes.json"), []byte(tc.file), 0600); err != nil {
					t.Fatal(err)
				}
			}
			h, slug, err := ResolveHouse(tc.query)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("expected error containing %q, got %v", tc.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if h.URL != tc.wantURL || slug != tc.wantSlug {
				t.Fatalf("got (%q, %q), want (%q, %q)", h.URL, slug, tc.wantURL, tc.wantSlug)
			}
		})
	}
}
