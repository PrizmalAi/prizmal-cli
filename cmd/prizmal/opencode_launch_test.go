package main

import (
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/PrizmalAi/prizmal-cli/internal/stubserver"
)

// TestHarnessLaunchOpencode launches the real OpenCode through prizmal against
// the stub switch, on the switch key in the config file.
func TestHarnessLaunchOpencode(t *testing.T) { runHarnessLaunch(t, "opencode", harnessLaunchConfigKey) }

// TestHarnessLaunchOpencodeWithoutAModel runs OpenCode's one-shot mode on a pipe
// with no model named: the menu cannot open, so the launch fails and lists the
// names the stub's switch key routes.
func TestHarnessLaunchOpencodeWithoutAModel(t *testing.T) {
	runHarnessLaunchWithoutAModel(t, "opencode")
}

// TestHarnessLaunchOpencodeFromDeviceLogin pins that a device-login launch of
// OpenCode starts and authenticates. The stub accepts only the device token its
// own refresh handed out, and the inline config carries no key, so the reply on
// stdout proves the plugin's chat.headers hook ran `prizmal auth token` and set
// the Authorization header.
func TestHarnessLaunchOpencodeFromDeviceLogin(t *testing.T) {
	runHarnessLaunch(t, "opencode", harnessLaunchDeviceLogin)
}

// TestHarnessLaunchOpencodeOutlivesOneDeviceToken runs a real OpenCode session
// across the expiry of a device token. The stub mints a short-lived token on
// every refresh, refuses an expired one, and answers the first two turns with a
// bash call that sleeps, so the session makes several requests over more than
// one token life. It fails when OpenCode keeps sending the first token.
func TestHarnessLaunchOpencodeOutlivesOneDeviceToken(t *testing.T) {
	skipHarnessLaunchInShortMode(t)
	harnessPath := harnessLaunchOnPath(t, "opencode")

	issuer := stubserver.NewDeviceTokenIssuer(piDeviceTokenLife)
	srv := stubserver.NewServer(
		stubserver.WithModels(harnessLaunchModel),
		stubserver.WithShortLivedDeviceTokens(issuer),
		stubserver.WithPiToolLoop(2, piToolTurnSleep),
	)
	t.Cleanup(srv.Close)

	prizmalBin, home, project := harnessLaunchSandbox(t, srv.URL, true)
	harnessArgs := harnessLaunchCases["opencode"].args
	stdout, stderr, timedOut, runErr := runHarnessCommand(t, prizmalBin, home, project, harnessPath, "opencode", harnessArgs)

	if !strings.Contains(stdout, stubserver.Reply) {
		t.Fatalf("opencode did not finish the session (run error: %v, timed out: %v)\n--- stdout ---\n%s\n--- stderr ---\n%s",
			runErr, timedOut, tail(stdout, 50), tail(stderr, 50))
	}
	if accepted := issuer.AcceptedValues(); len(accepted) < 2 {
		t.Fatalf("opencode presented %d accepted device token(s) %v; it kept the first token instead of refreshing",
			len(accepted), accepted)
	}
	if !issuer.CrossedExpiry() {
		t.Fatalf("no accepted request arrived after the first token's life passed; the session never crossed an expiry")
	}
	if n := issuer.RejectedExpired(); n > 0 {
		t.Fatalf("the stub refused %d expired token(s); opencode sent a token past its life", n)
	}
}

// TestHarnessLaunchOpencodeOffersSearchToTheModel pins that the model sees
// prizmal_search as a tool of its own. OpenCode 2.x files every tool that does
// not opt out of Code Mode under its single execute tool, where the model finds
// it only by writing a program. A direct call by name still runs it, so the
// search turn alone cannot tell the two apart: the tools array of each chat
// request is what the model is offered.
func TestHarnessLaunchOpencodeOffersSearchToTheModel(t *testing.T) {
	skipHarnessLaunchInShortMode(t)
	harnessPath := harnessLaunchOnPath(t, "opencode")

	rec := &stubserver.Recorder{}
	searches := &searchRequests{}
	srv := stubserver.NewServer(
		stubserver.WithModels(harnessLaunchModel),
		stubserver.WithRecorder(rec),
		stubserver.WithToolSteps(stubserver.ToolStep{Name: "prizmal_search", Args: `{"query":"anything"}`}),
		searches.option(),
	)
	t.Cleanup(srv.Close)
	launchOpencodeToReply(t, harnessPath, srv.URL, false, harnessLaunchCases["opencode"].args)

	// A title request offers no tools at all, so only a turn that offers some
	// can be missing the search tool.
	turns := 0
	for _, call := range rec.ModelCalls() {
		names := chatToolNames(call.Body)
		if call.Path != "/v1/chat/completions" || len(names) == 0 {
			continue
		}
		turns++
		t.Logf("a chat request offered the model %v", names)
		if !slices.Contains(names, "prizmal_search") {
			t.Fatalf("a chat request offered the model %v, without prizmal_search", names)
		}
	}
	if turns == 0 {
		t.Fatal("the stub recorded no chat request that offers tools")
	}
	if len(searches.authorizations()) == 0 {
		t.Fatal("the search turn never reached /v1/responses")
	}
}

// searchRequests records the Authorization header of every request to
// /v1/responses, the route the search tool calls.
type searchRequests struct {
	mu   sync.Mutex
	auth []string
}

func (s *searchRequests) option() stubserver.ServerOption {
	return stubserver.WithRequestLog(func(r stubserver.Request) {
		if r.Path == "/v1/responses" {
			s.mu.Lock()
			s.auth = append(s.auth, r.Authorization)
			s.mu.Unlock()
		}
	})
}

func (s *searchRequests) authorizations() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.auth)
}

// launchOpencodeToReply runs OpenCode through prizmal with harnessArgs against
// the stub at srvURL, and fails the test unless the stub's reply reaches stdout.
func launchOpencodeToReply(t *testing.T, harnessPath, srvURL string, enrollDevice bool, harnessArgs []string) {
	t.Helper()
	prizmalBin, home, project := harnessLaunchSandbox(t, srvURL, enrollDevice)
	stdout, stderr, timedOut, runErr := runHarnessCommand(t, prizmalBin, home, project, harnessPath, "opencode", harnessArgs)
	if !strings.Contains(stdout, stubserver.Reply) {
		t.Fatalf("opencode did not finish the session (run error: %v, timed out: %v)\n--- stdout ---\n%s\n--- stderr ---\n%s",
			runErr, timedOut, tail(stdout, 50), tail(stderr, 50))
	}
}

// chatToolNames lists the function names a chat completions request offers.
func chatToolNames(body map[string]any) []string {
	tools, _ := body["tools"].([]any)
	names := make([]string, 0, len(tools))
	for _, tool := range tools {
		entry, _ := tool.(map[string]any)
		function, _ := entry["function"].(map[string]any)
		if name, ok := function["name"].(string); ok {
			names = append(names, name)
		}
	}
	return names
}

// TestHarnessLaunchOpencodeSearchOutlivesOneDeviceToken pins that the search
// tool authenticates with a fresh token too. The stub scripts a sleep that
// outlasts the first token and then a prizmal_search call, and refuses any
// expired token, so the /v1/responses request the tool makes must carry a token
// minted after the first expired.
func TestHarnessLaunchOpencodeSearchOutlivesOneDeviceToken(t *testing.T) {
	skipHarnessLaunchInShortMode(t)
	harnessPath := harnessLaunchOnPath(t, "opencode")

	issuer := stubserver.NewDeviceTokenIssuer(piDeviceTokenLife)
	searches := &searchRequests{}
	srv := stubserver.NewServer(
		stubserver.WithModels(harnessLaunchModel),
		stubserver.WithShortLivedDeviceTokens(issuer),
		stubserver.WithToolSteps(
			stubserver.ToolStep{Name: "bash", Args: `{"command":"sleep 3","description":"wait"}`},
			stubserver.ToolStep{Name: "prizmal_search", Args: `{"query":"anything"}`},
		),
		searches.option(),
	)
	t.Cleanup(srv.Close)
	launchOpencodeToReply(t, harnessPath, srv.URL, true, harnessLaunchCases["opencode"].args)

	searchAuth := searches.authorizations()
	if len(searchAuth) == 0 {
		t.Fatal("the search tool never called /v1/responses")
	}
	if n := issuer.RejectedExpired(); n > 0 {
		t.Fatalf("the stub refused %d expired token(s); the search tool sent a token past its life", n)
	}
	if strings.HasSuffix(searchAuth[0], "-1") {
		t.Fatalf("the search request carried the launch's first token %q", searchAuth[0])
	}
}

// TestHarnessLaunchOpencodeSendsTheChosenEffort pins that --variant reaches
// the wire. The stub marks the launch's model as a reasoning model. A run that
// asks for the high effort must send reasoning_effort "high" on every chat
// request that offers tools, and a run that names no variant must send none,
// so the route keeps its own effort.
func TestHarnessLaunchOpencodeSendsTheChosenEffort(t *testing.T) {
	skipHarnessLaunchInShortMode(t)
	harnessPath := harnessLaunchOnPath(t, "opencode")

	for _, tc := range []struct {
		name string
		args []string
		want any
	}{
		{name: "high", args: []string{"run", "--variant", "high", harnessLaunchPrompt}, want: "high"},
		{name: "max", args: []string{"run", "--variant", "max", harnessLaunchPrompt}, want: "max"},
		{name: "no variant", args: []string{"run", harnessLaunchPrompt}, want: nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := &stubserver.Recorder{}
			srv := stubserver.NewServer(
				stubserver.WithEntries(stubserver.Entry{ID: harnessLaunchModel, Reasoning: true}),
				stubserver.WithRecorder(rec),
			)
			t.Cleanup(srv.Close)
			launchOpencodeToReply(t, harnessPath, srv.URL, false, tc.args)

			turns := 0
			for _, call := range rec.ModelCalls() {
				if call.Path != "/v1/chat/completions" {
					continue
				}
				if tools, _ := call.Body["tools"].([]any); len(tools) == 0 {
					continue
				}
				turns++
				got := call.Body["reasoning_effort"]
				t.Logf("a chat request carried reasoning_effort %v", got)
				if got != tc.want {
					t.Fatalf("a chat request carried reasoning_effort %v, want %v", got, tc.want)
				}
			}
			if turns == 0 {
				t.Fatal("the stub recorded no chat request that offers tools")
			}
		})
	}
}
