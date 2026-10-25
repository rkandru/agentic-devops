package main

import (
	"strings"
	"testing"
	"time"
)

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func required() map[string]string {
	return map[string]string{
		"GITHUB_APP_ID": "42", "GITHUB_APP_KEY_FILE": "/secrets/key.pem", "DATABASE_URL": "postgres://x",
		"S3_BUCKET": "b", "FACTORY_REPOS": "rkandru/factory-sandbox=coder, rkandru/talos-homelab=coder",
	}
}

func TestSettingsDefaultsAndRepos(t *testing.T) {
	s, err := loadSettings(env(required()))
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Repos) != 2 || s.Repos[1].Name != "rkandru/talos-homelab" || s.Repos[1].Agent != "coder" {
		t.Errorf("repos = %+v", s.Repos)
	}
	if s.CIWait != 30*time.Minute {
		t.Errorf("CIWait = %v, want 30 minutes", s.CIWait)
	}
	if s.SessionRetention != 7*24*time.Hour {
		t.Errorf("SessionRetention = %v, want a week", s.SessionRetention)
	}
	if s.SweepInterval != time.Minute || s.MaxRuns != 1 || s.Listen != ":8080" || s.S3Prefix != "factory-local/" {
		t.Errorf("defaults = %+v", s)
	}
}

func TestSettingsRejectBadInput(t *testing.T) {
	for name, tc := range map[string]struct {
		mutate func(map[string]string)
		want   string
	}{
		"missing app id":   {func(m map[string]string) { delete(m, "GITHUB_APP_ID") }, "GITHUB_APP_ID"},
		"bad app id":       {func(m map[string]string) { m["GITHUB_APP_ID"] = "abc" }, "GITHUB_APP_ID"},
		"missing database": {func(m map[string]string) { delete(m, "DATABASE_URL") }, "DATABASE_URL"},
		"no repos":         {func(m map[string]string) { delete(m, "FACTORY_REPOS") }, "FACTORY_REPOS"},
		"malformed repo":   {func(m map[string]string) { m["FACTORY_REPOS"] = "justaname" }, "owner/name=agent"},
		"bad sweep":        {func(m map[string]string) { m["SWEEP_INTERVAL"] = "soon" }, "SWEEP_INTERVAL"},
		"bad retention":    {func(m map[string]string) { m["SESSION_RETENTION"] = "-1h" }, "SESSION_RETENTION"},
		"bad ci wait":      {func(m map[string]string) { m["CI_WAIT_LIMIT"] = "soon" }, "CI_WAIT_LIMIT"},
		"zero concurrency": {func(m map[string]string) { m["MAX_CONCURRENT_RUNS"] = "0" }, "MAX_CONCURRENT_RUNS"},
	} {
		m := required()
		tc.mutate(m)
		if _, err := loadSettings(env(m)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want mention of %q", name, err, tc.want)
		}
	}
}
