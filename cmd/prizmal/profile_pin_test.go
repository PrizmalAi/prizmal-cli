package main

import (
	"strings"
	"testing"

	"github.com/PrizmalAi/prizmal-cli/internal/config"
	"github.com/PrizmalAi/prizmal-cli/internal/envconfig"
	launcher "github.com/PrizmalAi/prizmal-cli/internal/launcher"
)

// TestTheLaunchPinsTheResolvedProfile covers the three sources a launch can
// take its profile from, and the stale variable a selection must override: the
// harness environment carries the resolved name once, whatever the shell
// exported.
func TestTheLaunchPinsTheResolvedProfile(t *testing.T) {
	cfg := &config.Config{
		ActiveProfile: "staging",
		Profiles: map[string]config.Profile{
			"staging": {BaseURL: "https://api.staging.prizmal.ai", DeviceLogin: true},
			"sandbox": {BaseURL: "http://127.0.0.1:8080", APIKey: config.NewPlainAPIKey("sk-invented")},
		},
	}
	cases := []struct {
		name, flag, env, want string
	}{
		{"--profile wins over a stale variable", "sandbox", "stale", "sandbox"},
		{"the variable wins over active_profile", "", "sandbox", "sandbox"},
		{"active_profile is the fallback", "", "", "staging"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(envconfig.ProfileEnvVar, tc.env)
			t.Cleanup(func() { envconfig.SetProfile("") })

			name, err := config.SelectProfile(cfg, tc.flag, tc.env)
			if err != nil {
				t.Fatalf("SelectProfile: %v", err)
			}
			envconfig.SetProfile(name)

			env := launcher.ChildEnv(nil, nil)
			count := 0
			for _, kv := range env {
				if strings.HasPrefix(kv, envconfig.ProfileEnvVar+"=") {
					count++
					if kv != envconfig.ProfileEnvVar+"="+tc.want {
						t.Errorf("child env carries %q, want %q", kv, envconfig.ProfileEnvVar+"="+tc.want)
					}
				}
			}
			if count != 1 {
				t.Fatalf("%s appears %d times in the child env, want once", envconfig.ProfileEnvVar, count)
			}
		})
	}
}
