package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/PrizmalAi/prizmal-cli/internal/device"
	"github.com/PrizmalAi/prizmal-cli/internal/envconfig"
	"github.com/PrizmalAi/prizmal-cli/internal/internaltest"
	"github.com/PrizmalAi/prizmal-cli/internal/relay"
)

func TestDeviceRelayTokenSourceRefreshesAndReplays(t *testing.T) {
	internaltest.SandboxedHome(t)
	if _, _, err := device.LoadOrCreateKey(); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var refreshes int
	var apiAuthorizations []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/v1/cli/token":
			mu.Lock()
			refreshes++
			attempt := refreshes
			mu.Unlock()
			token := "pz-s-dt-old"
			if attempt == 2 {
				token = "pz-s-dt-new"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"device_token": token,
				"expires_in":   600,
			})
		case "/v1/models":
			auth := req.Header.Get("Authorization")
			mu.Lock()
			apiAuthorizations = append(apiAuthorizations, auth)
			attempt := len(apiAuthorizations)
			mu.Unlock()
			if attempt == 1 {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = io.WriteString(w, `{"data":[]}`)
		default:
			http.NotFound(w, req)
		}
	}))
	defer upstream.Close()

	envconfig.SetBaseURL(upstream.URL)
	t.Cleanup(func() { envconfig.SetBaseURL("") })
	source, err := launchTokenSource(true, "")
	if err != nil {
		t.Fatal(err)
	}
	r, err := relay.New(envconfig.UnversionedBaseURL(), source)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()

	requestModels := func() {
		t.Helper()
		req, err := http.NewRequest(http.MethodGet, r.URL()+"/models", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+r.Placeholder())
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("models status = %d, want 200", resp.StatusCode)
		}
	}

	requestModels()
	requestModels()
	mu.Lock()
	defer mu.Unlock()
	if refreshes != 2 {
		t.Fatalf("device refreshes = %d, want one initial token and one forced refresh", refreshes)
	}
	want := []string{"Bearer pz-s-dt-old", "Bearer pz-s-dt-new", "Bearer pz-s-dt-new"}
	if strings.Join(apiAuthorizations, "\n") != strings.Join(want, "\n") {
		t.Fatalf("models authorizations = %v, want %v", apiAuthorizations, want)
	}
}

// TestDeviceRelayUsesTheWinnersTokenAfterTwoRefusals pins the refused bearer as
// the one that request carried: two requests that carried the same stale token
// must produce one refresh, and the second replay must carry the token the
// first refresh minted. Refusing the cache's token instead spends a second
// refresh, which the Switch answers with 429, and the second request fails with
// a credential the winner had already made good.
func TestDeviceRelayUsesTheWinnersTokenAfterTwoRefusals(t *testing.T) {
	internaltest.SandboxedHome(t)
	if _, _, err := device.LoadOrCreateKey(); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var refreshes int
	var apiAuthorizations []string
	// staleArrived releases both stale requests into their 401 together, so the
	// two refusals really are concurrent.
	staleArrived := make(chan struct{})
	var staleSeen int
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/v1/cli/token":
			mu.Lock()
			refreshes++
			attempt := refreshes
			mu.Unlock()
			if attempt > 1 {
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"device_token": "pz-s-dt-winner",
				"expires_in":   600,
			})
		case "/v1/models":
			auth := req.Header.Get("Authorization")
			mu.Lock()
			apiAuthorizations = append(apiAuthorizations, auth)
			stale := auth == "Bearer pz-s-dt-stale"
			if stale {
				staleSeen++
				if staleSeen == 2 {
					close(staleArrived)
				}
			}
			mu.Unlock()
			if stale {
				select {
				case <-staleArrived:
				case <-time.After(5 * time.Second):
				}
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = io.WriteString(w, `{"data":[]}`)
		default:
			http.NotFound(w, req)
		}
	}))
	defer upstream.Close()

	envconfig.SetBaseURL(upstream.URL)
	t.Cleanup(func() { envconfig.SetBaseURL("") })
	dir, err := device.Dir()
	if err != nil {
		t.Fatal(err)
	}
	// The cache the relay starts from: a token the Switch will refuse.
	stale := &device.CachedToken{Token: "pz-s-dt-stale", Expiry: time.Now().Add(time.Hour), LifetimeSecs: 600}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(stale)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, device.TokenFileName), data, 0o600); err != nil {
		t.Fatal(err)
	}

	source, err := launchTokenSource(true, "")
	if err != nil {
		t.Fatal(err)
	}
	r, err := relay.New(envconfig.UnversionedBaseURL(), source)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()

	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			req, err := http.NewRequest(http.MethodGet, r.URL()+"/models", nil)
			if err != nil {
				t.Errorf("request %d: %v", i+1, err)
				return
			}
			req.Header.Set("Authorization", "Bearer "+r.Placeholder())
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Errorf("request %d: %v", i+1, err)
				return
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Errorf("request %d status = %d, want 200", i+1, resp.StatusCode)
			}
		}(i)
	}
	wg.Wait()

	mu.Lock()
	defer mu.Unlock()
	if refreshes != 1 {
		t.Fatalf("device refreshes = %d, want one for two refusals of the same token", refreshes)
	}
	// Both requests are refused on the stale token, and each is replayed with
	// the winner's, which the single refresh minted.
	want := []string{"Bearer pz-s-dt-stale", "Bearer pz-s-dt-stale", "Bearer pz-s-dt-winner", "Bearer pz-s-dt-winner"}
	if strings.Join(apiAuthorizations, "\n") != strings.Join(want, "\n") {
		t.Fatalf("models authorizations = %v, want %v", apiAuthorizations, want)
	}
}

func TestShouldUseRelay(t *testing.T) {
	originalFlag := relayFlag
	originalDeviceMode := envconfig.DeviceMode()
	t.Cleanup(func() {
		relayFlag = originalFlag
		envconfig.SetDeviceMode(originalDeviceMode)
	})

	for _, tc := range []struct {
		name        string
		flag        bool
		deviceMode  bool
		integration string
		want        bool
	}{
		{name: "flag any harness", flag: true, integration: "claude", want: true},
		{name: "Cline device login without flag", deviceMode: true, integration: "cline", want: true},
		{name: "other harness device login without flag", deviceMode: true, integration: "codex", want: false},
		{name: "Cline switch key without flag", integration: "cline", want: true},
		{name: "other harness switch key without flag", integration: "codex", want: false},
		{name: "Kilo device login without flag", deviceMode: true, integration: "kilo", want: true},
		{name: "Kilo switch key without flag", integration: "kilo", want: true},
		{name: "nothing selected", integration: "pi", want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			relayFlag = tc.flag
			envconfig.SetDeviceMode(tc.deviceMode)
			if got := shouldUseRelay(tc.integration); got != tc.want {
				t.Fatalf("shouldUseRelay(%q) = %v, want %v", tc.integration, got, tc.want)
			}
		})
	}
}
