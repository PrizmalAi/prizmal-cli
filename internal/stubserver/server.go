// Package stubserver provides a deterministic HTTP server that speaks the
// three wire dialects the coding-agent harnesses use (OpenAI chat/completions,
// OpenAI responses, Anthropic messages), plus their probe endpoints. It is
// intended for CI end-to-end harness tests: point the harness at the stub
// server's URL, pass the stub key, and assert deterministic responses without
// billing real provider tokens.
package stubserver

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// StubKey is the API key tests should pass via envconfig.SetAPIKey.
const StubKey = "stub-key"

// Reply is the placeholder text of every answer. It is distinctive so that a
// test can find it in a harness's output, where the bare word "stub" could
// also come from a model id or an error message.
const Reply = "PRIZMAL-STUB-REPLY"

// SummaryReply is the answer a usage plan gives a compaction request: an
// analysis block and a summary, the shape the compaction's parser looks for
// (the request's instructions end with a REMINDER to produce it). Its text is
// distinctive, so a test can find the compaction's answer in the reply of the
// request that asked for it.
const SummaryReply = "<analysis>None needed.</analysis>\n<summary>\nSummary: the stub switch answered the compaction request.\n</summary>"

// New returns a running httptest.Server that speaks all three dialects.
// Callers must defer Close it.
func New() *httptest.Server {
	return NewServer()
}

// NewWithModels returns a running stub server whose /v1/models lists exactly
// ids, each as text-only, in place of the default fixture. It is for tests
// that render a catalog, where the names on screen are the point.
func NewWithModels(ids ...string) *httptest.Server {
	return NewServer(WithModels(ids...))
}

// NewWithDeviceApproval returns a running stub server whose POST /v1/cli/token
// approves a device: it answers 200 with a fixed device token, a 600-second
// expiry and a fixed reauth_by. Without it the route answers 404, so a login
// stays pending, which is the state the pending screen records.
func NewWithDeviceApproval() *httptest.Server {
	return NewServer(WithDeviceApproval())
}

// NewWithEntries is NewWithModels for entries that carry a tier or a
// description.
func NewWithEntries(entries ...Entry) *httptest.Server {
	return NewServer(WithEntries(entries...))
}

// DeviceToken and DeviceReauthBy are the fixed values the approving stub
// returns. They are constants so an approved login screen is deterministic.
const (
	DeviceToken    = "pz-d-dt-stub-token"
	DeviceReauthBy = "2026-10-08T00:00:00Z"
)

// Entry is one /v1/models entry. Tier and Description are sent only when set.
type Entry struct {
	ID          string
	Tier        string
	Description string
	// Tiers is the `tiers` array: every generic tier the Switch lists.
	Tiers []string
	// Reasoning sends `reasoning: true`, the Switch's mark of a model that
	// takes a reasoning effort.
	Reasoning bool
}

// Recorder keeps the JSON body of every POST /v1/responses the stub receives,
// so a test can assert on what a harness sent.
type Recorder struct {
	mu     sync.Mutex
	bodies []map[string]any
	calls  []ModelCall
}

// ModelCall is the model name one inference request carried and whether the
// stub served it. A refused call is the Switch's refusal of a name that is not
// a model or an alias.
type ModelCall struct {
	Path   string
	Model  string
	Served bool
	// Body is the decoded request body, nil when it was not JSON.
	Body map[string]any
}

// ModelCalls returns every inference request the stub received, oldest first,
// with the model it named and whether it served it.
func (r *Recorder) ModelCalls() []ModelCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]ModelCall(nil), r.calls...)
}

// RefusedModels returns the model names the stub refused, oldest first.
func (r *Recorder) RefusedModels() []string {
	var refused []string
	for _, call := range r.ModelCalls() {
		if !call.Served {
			refused = append(refused, call.Model)
		}
	}
	return refused
}

func (r *Recorder) noteModel(call ModelCall) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, call)
}

// ResponsesBodies returns a copy of the recorded request bodies, oldest first.
func (r *Recorder) ResponsesBodies() []map[string]any {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]map[string]any(nil), r.bodies...)
}

// WithRecorder records every responses request into rec.
func WithRecorder(rec *Recorder) ServerOption {
	return func(c *serverConfig) { c.recorder = rec }
}

// serverConfig is what the options build: the /v1/models fixture, and whether
// POST /v1/cli/token approves the device. The two are independent, so a test
// can set either, both, or neither.
type serverConfig struct {
	models         []map[string]any
	deviceApproved bool
	// approveAfter, when above zero, keeps the device pending until that many
	// refresh requests have arrived. refreshes counts them.
	approveAfter int32
	refreshes    atomic.Int32
	deviceOnly   bool
	// noApprovalPage makes GET /v1/cli/config answer 404, like a Switch that
	// predates the route. By default the stub reports an approval page.
	noApprovalPage bool
	// revokeFirst answers the first refresh with 401 DEVICE_REVOKED, the one
	// answer the Switch gives a revoked device's key, then follows the
	// approval options. revoked records that the first answer went out.
	revokeFirst bool
	// reauthFirst answers the first refresh with 401 REAUTH_REQUIRED, as the
	// Switch does for a key whose sign-in deadline passed, then follows the
	// approval options. reauthSent records that the first answer went out.
	reauthFirst bool
	// reauthAlways answers every refresh with 401 REAUTH_REQUIRED, as the
	// Switch does for a key whose sign-in deadline passed and that nobody
	// approved again.
	reauthAlways bool
	// reauthBy overrides DeviceReauthBy as the sign-in deadline an approved
	// refresh reports; reauthBySet records that it was given, and an empty
	// value then omits the field, as for a Directory Sync-managed member.
	reauthBy    string
	reauthBySet bool
	// laterAfter, when above zero, makes the nth approved refresh and every
	// later one report a deadline a week past reauthBy, as the Switch does once
	// the device is approved again. approvals counts approved refreshes.
	laterAfter          int32
	approvals           atomic.Int32
	reauthSent          atomic.Bool
	revoked             atomic.Bool
	issuer              *DeviceTokenIssuer
	toolLoop            *toolScript
	usagePlan           *UsagePlan
	recorder            *Recorder
	codexModels         bool
	modelsStatus        int
	rejectFirstResponse bool
	requestLog          func(Request)
	chargePico          int64
}

// Request is what the request log records: enough to tell which credential a
// call carried, and never the body.
type Request struct {
	Method        string
	Path          string
	Query         string
	Authorization string
}

// ServerOption configures a stub server.
type ServerOption func(*serverConfig)

// WithDeviceTokenOnly makes the stub accept one credential: the device token
// its own POST /v1/cli/token hands out. Every other bearer and every x-api-key
// is refused with 401, so a launch that reaches the harness authenticated with
// the token a refresh minted, rather than with the switch key the config
// already held. It approves the device, so it stands alone as well as beside
// WithDeviceApproval.
func WithDeviceTokenOnly() ServerOption {
	return func(c *serverConfig) {
		c.deviceApproved = true
		c.deviceOnly = true
	}
}

// WithShortLivedDeviceTokens makes the stub mint a fresh token on every device
// refresh and accept only a token that has not expired. A token presented after
// its life is refused with 401, so a session that reuses its first token stops
// and only one that refreshes keeps running. issuer records what the stub
// handed out and what the harness presented, so a test can assert a session
// crossed an expiry. It approves the device as well.
//
// An issuer takes precedence over WithDeviceTokenOnly: the refresh endpoint
// hands out the issuer's tokens and never the fixed DeviceToken, and the stub
// accepts only the issuer's unexpired tokens, so the fixed one is refused.
func WithShortLivedDeviceTokens(issuer *DeviceTokenIssuer) ServerOption {
	return func(c *serverConfig) {
		c.deviceApproved = true
		c.issuer = issuer
	}
}

// WithTurnCharge makes the chat-completions route report a charge of pico
// pico-dollars (dollars times 10^12) on the last chunk of a turn that ends in
// a reply, as the Switch does for a billed tenant: usage.charged_total_pico and
// usage.cost in dollars. A tool step carries none.
func WithTurnCharge(pico int64) ServerOption {
	return func(c *serverConfig) { c.chargePico = pico }
}

// WithPiToolLoop makes the chat-completions route answer a bash tool call that
// sleeps for sleep on the first turns requests, then answer with Reply. A real
// Pi session runs bash between turns, so one launch produces several inference
// requests spread over wall-clock time, which is what a test needs to cross a
// short device-token expiry. It is Pi-specific because it names Pi's bash tool.
func WithPiToolLoop(turns int, sleep time.Duration) ServerOption {
	return func(c *serverConfig) {
		steps := make([]ToolStep, turns)
		for i := range steps {
			steps[i] = ToolStep{Name: "bash", Args: fmt.Sprintf(`{"command":%q}`, "sleep "+fmt.Sprintf("%g", sleep.Seconds()))}
		}
		c.toolLoop = &toolScript{steps: steps}
	}
}

// WithToolSteps makes the chat-completions route answer each of its first
// requests with the next scripted tool call, then with Reply. A test uses it to
// make a harness call a tool the harness itself provides.
func WithToolSteps(steps ...ToolStep) ServerOption {
	return func(c *serverConfig) {
		c.toolLoop = &toolScript{steps: steps}
	}
}

// DeviceTokenIssuer mints short-lived device tokens and records what the stub
// handed out and what a harness presented. It is safe for concurrent use: an
// httptest handler may serve several requests at once.
type DeviceTokenIssuer struct {
	ttl time.Duration

	mu        sync.Mutex
	minted    []issuedToken
	presented []presentedToken
}

type issuedToken struct {
	value  string
	expiry time.Time
}

type presentedToken struct {
	value string
	at    time.Time
}

// NewDeviceTokenIssuer returns an issuer whose tokens live for ttl. A ttl
// short is deliberate in a test: the helper reuses a cached token only while
// half its lifetime remains (device.CacheMargin), so a short life forces a fresh
// refresh soon after each issue and an expiry the test can
// cross in seconds.
func NewDeviceTokenIssuer(ttl time.Duration) *DeviceTokenIssuer {
	return &DeviceTokenIssuer{ttl: ttl}
}

// Token mints a fresh token at now.
func (i *DeviceTokenIssuer) Token(now time.Time) string {
	i.mu.Lock()
	defer i.mu.Unlock()
	value := fmt.Sprintf("pz-d-dt-stub-%d", len(i.minted)+1)
	i.minted = append(i.minted, issuedToken{value: value, expiry: now.Add(i.ttl)})
	return value
}

// accept records a presented token and reports whether it is one the issuer
// minted and has not expired. An empty or unknown token is refused, as is one
// whose life has passed.
func (i *DeviceTokenIssuer) accept(value string, now time.Time) bool {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.presented = append(i.presented, presentedToken{value: value, at: now})
	for _, minted := range i.minted {
		if minted.value == value {
			return now.Before(minted.expiry)
		}
	}
	return false
}

// Issued reports how many tokens the stub handed out.
func (i *DeviceTokenIssuer) Issued() int {
	i.mu.Lock()
	defer i.mu.Unlock()
	return len(i.minted)
}

// AcceptedValues reports the distinct token values the harness presented that
// the issuer accepted at the time. It is the count a test asserts to prove the
// harness presented a token minted after an earlier one expired.
func (i *DeviceTokenIssuer) AcceptedValues() []string {
	i.mu.Lock()
	defer i.mu.Unlock()
	seen := make(map[string]bool)
	var accepted []string
	for _, p := range i.presented {
		for _, m := range i.minted {
			if m.value == p.value && p.at.Before(m.expiry) && !seen[p.value] {
				seen[p.value] = true
				accepted = append(accepted, p.value)
			}
		}
	}
	return accepted
}

// RejectedExpired reports how many requests presented a token that had already
// expired, which the stub refused. A session that refreshes never produces one.
func (i *DeviceTokenIssuer) RejectedExpired() int {
	i.mu.Lock()
	defer i.mu.Unlock()
	count := 0
	for _, p := range i.presented {
		for _, m := range i.minted {
			if m.value == p.value && !p.at.Before(m.expiry) {
				count++
			}
		}
	}
	return count
}

// CrossedExpiry reports whether the session ran past the life of its first
// token: an accepted request carried a token minted after the first token
// expired. It is the assertion a test makes to prove a session outlived one
// device token rather than merely refreshing while every token was still valid.
func (i *DeviceTokenIssuer) CrossedExpiry() bool {
	i.mu.Lock()
	defer i.mu.Unlock()
	if len(i.minted) < 2 {
		return false
	}
	firstExpiry := i.minted[0].expiry
	for _, p := range i.presented {
		if !p.at.After(firstExpiry) {
			continue
		}
		for _, m := range i.minted {
			if m.value == p.value && p.at.Before(m.expiry) {
				return true
			}
		}
	}
	return false
}

// ToolStep is one scripted tool call: the tool's name and its JSON arguments.
type ToolStep struct {
	Name string
	Args string
}

// toolScript is the state of WithPiToolLoop and WithToolSteps: the tool calls
// still to answer with, one per chat-completions request, before the reply.
type toolScript struct {
	mu     sync.Mutex
	steps  []ToolStep
	cursor int
}

// next returns the tool call the current request gets, and false once the
// steps are spent.
func (l *toolScript) next() (ToolStep, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.cursor >= len(l.steps) {
		return ToolStep{}, false
	}
	step := l.steps[l.cursor]
	l.cursor++
	return step, true
}

// WithModels serves exactly ids from /v1/models, each as text-only.
func WithModels(ids ...string) ServerOption {
	return func(c *serverConfig) {
		models := make([]map[string]any, 0, len(ids))
		for _, id := range ids {
			models = append(models, map[string]any{
				"id":                id,
				"input_modalities":  []string{"text"},
				"output_modalities": []string{"text"},
			})
		}
		c.models = models
	}
}

// WithEntries serves entries from /v1/models, sending a tier or description
// only when the entry has one.
func WithEntries(entries ...Entry) ServerOption {
	return func(c *serverConfig) {
		models := make([]map[string]any, 0, len(entries))
		for _, e := range entries {
			model := map[string]any{
				"id":                e.ID,
				"input_modalities":  []string{"text"},
				"output_modalities": []string{"text"},
			}
			if e.Tier != "" {
				model["tier"] = e.Tier
			}
			if len(e.Tiers) > 0 {
				model["tiers"] = e.Tiers
			}
			if e.Description != "" {
				model["description"] = e.Description
			}
			if e.Reasoning {
				model["reasoning"] = true
			}
			models = append(models, model)
		}
		c.models = models
	}
}

// WithCodexModels makes GET /v1/models answer the shape Codex expects,
// {"models":[ModelInfo]}, when the request carries client_version, which Codex
// adds to its discovery call. Any other request keeps the OpenAI list.
func WithCodexModels() ServerOption {
	return func(c *serverConfig) { c.codexModels = true }
}

// WithoutModels makes GET /v1/models answer 404, a Switch with no discovery.
func WithoutModels() ServerOption {
	return func(c *serverConfig) { c.modelsStatus = http.StatusNotFound }
}

// WithFailingModels makes GET /v1/models answer 500.
func WithFailingModels() ServerOption {
	return func(c *serverConfig) { c.modelsStatus = http.StatusInternalServerError }
}

// WithRejectFirstResponse answers the first POST /v1/responses with 401, as a
// Switch does for an expired credential, and serves every later one.
func WithRejectFirstResponse() ServerOption {
	return func(c *serverConfig) { c.rejectFirstResponse = true }
}

// WithRequestLog calls log for every request, before the stub answers. The
// stub serves concurrently, so log must be safe to call from several
// goroutines.
func WithRequestLog(log func(Request)) ServerOption {
	return func(c *serverConfig) { c.requestLog = log }
}

// WithDeviceApproval makes POST /v1/cli/token approve the device. Without it
// that route answers 404, the pending state.
func WithDeviceApproval() ServerOption {
	return func(c *serverConfig) { c.deviceApproved = true }
}

// WithoutApprovalPage makes GET /v1/cli/config answer 404, as a Switch that
// predates the route does. Without it the stub reports ApprovalURL.
func WithoutApprovalPage() ServerOption {
	return func(c *serverConfig) { c.noApprovalPage = true }
}

// WithDeviceReauthFirst makes the first POST /v1/cli/token answer 401
// REAUTH_REQUIRED, as the Switch does for a key whose sign-in deadline passed,
// and every later one follow the approval options. A login then meets an
// expired key, shows the approval link, and waits for the approval it asks for.
func WithDeviceReauthFirst() ServerOption {
	return func(c *serverConfig) { c.reauthFirst = true }
}

// WithDeviceSignInExpired makes every POST /v1/cli/token answer 401
// REAUTH_REQUIRED, as the Switch does for a key whose sign-in deadline passed
// and that nobody approved again. A launch asks more than once, for its update
// check and for its own credential, and each one gets the same refusal.
func WithDeviceSignInExpired() ServerOption {
	return func(c *serverConfig) { c.reauthAlways = true }
}

// WithDeviceReauthBy sets the sign-in deadline an approved refresh reports, an
// RFC 3339 time, in place of DeviceReauthBy. An empty value omits the field,
// the answer for a member whose directory manages the sign-in.
func WithDeviceReauthBy(deadline string) ServerOption {
	return func(c *serverConfig) {
		c.reauthBy = deadline
		c.reauthBySet = true
	}
}

// WithDeviceReapprovalAfter makes the nth approved refresh, and each one after
// it, report a deadline a week later than the earlier ones. A device that is
// still approved refreshes successfully all along, so a re-approval is seen
// only as that later deadline.
func WithDeviceReapprovalAfter(n int) ServerOption {
	return func(c *serverConfig) { c.laterAfter = int32(n) }
}

// WithDeviceRevokedFirst makes the first POST /v1/cli/token answer 401
// DEVICE_REVOKED, as the Switch does for a revoked device's key, and every
// later one follow the approval options. A login then meets a revoked key and,
// once it makes a new one, the approval it asks for.
func WithDeviceRevokedFirst() ServerOption {
	return func(c *serverConfig) { c.revokeFirst = true }
}

// WithDeviceApprovalAfter approves the device on the nth refresh request and
// answers 404 before it. It gives a login time to show its pending screen and
// take a keypress before the approval lands.
func WithDeviceApprovalAfter(n int) ServerOption {
	return func(c *serverConfig) {
		c.deviceApproved = true
		c.approveAfter = int32(n)
	}
}

// UsagePlan is a test knob that makes the stub report usage, /v1/messages
// by /v1/messages, the way Claude Code reads it. A plan that starts a
// conversation near a compaction window makes Claude Code's next turn cross
// the threshold, so a test can watch the requests the client sends as its
// token count passes it.
//
// The plan counts every request the stub serves, so a test that wants a
// threshold crossed mid-conversation reads Requests() and asserts on what the
// client did as the numbers grew.
type UsagePlan struct {
	// InputTokens is the usage.input_tokens of request n, in order. The last
	// value repeats after the list runs out.
	inputTokens []int
	// Requests records one entry per /v1/messages request: the JSON-encoded
	// body, so a test can find the last message's text. Guarded by the mutex.
	mu       sync.Mutex
	bodies   []string
	received int
	// overflowLimit, when above zero, makes the stub refuse a request whose
	// planned usage passes it, with a 400 carrying overflowMessage.
	overflowLimit   int
	overflowMessage string
	// markers are the texts that identify a harness's compaction request, on
	// top of Claude Code's.
	markers []string
	// summary, when set, is the text a compaction request is answered with in
	// place of SummaryReply. A harness that parses a structured summary, such
	// as OpenCode 2.x, needs its own template.
	summary string
}

// SummaryReply sets the text a compaction request is answered with, in place
// of SummaryReply. It returns the plan.
func (p *UsagePlan) SummaryReply(text string) *UsagePlan {
	p.summary = text
	return p
}

// summaryText is the reply a compaction request gets.
func (p *UsagePlan) summaryText() string {
	if p.summary != "" {
		return p.summary
	}
	return SummaryReply
}

// CompactionMarkers adds texts that identify a harness's compaction request:
// a request whose body contains one is answered with the summary reply and a
// token count of 1, and is never refused. Claude Code's marker is built in.
// It returns the plan.
func (p *UsagePlan) CompactionMarkers(markers ...string) *UsagePlan {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.markers = append(p.markers, markers...)
	return p
}

// IsCompaction reports whether a request body is a compaction request.
func (p *UsagePlan) IsCompaction(body map[string]any) bool {
	raw, _ := json.Marshal(body)
	return p.isCompaction(string(raw))
}

func (p *UsagePlan) isCompaction(raw string) bool {
	if strings.Contains(raw, "CRITICAL: Respond with TEXT ONLY") {
		return true
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, m := range p.markers {
		if strings.Contains(raw, m) {
			return true
		}
	}
	return false
}

// NewUsagePlan builds a plan whose input_tokens follow values turn by turn.
func NewUsagePlan(inputTokens ...int) *UsagePlan {
	return &UsagePlan{inputTokens: inputTokens}
}

// OverflowAbove makes the stub refuse, with HTTP 400 invalid_request_error, a
// request whose planned input_tokens passes limit, the way an endpoint refuses
// a prompt past its window. In message, {tokens} stands for the planned count
// and {limit} for limit, so a test can spell the refusal the way a provider
// does or in a shape no client recognizes. A compaction request is never
// refused: the stub answers it with the summary. It returns the plan.
func (p *UsagePlan) OverflowAbove(limit int, message string) *UsagePlan {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.overflowLimit = limit
	p.overflowMessage = message
	return p
}

// WithUsagePlan installs the plan on the stub's /v1/messages route.
func WithUsagePlan(plan *UsagePlan) ServerOption {
	return func(c *serverConfig) { c.usagePlan = plan }
}

// Requests returns how many /v1/messages calls the stub has served.
func (p *UsagePlan) Requests() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.received
}

// LastBody returns the body of the most recent /v1/messages request, decoded
// into a map, or nil when no request arrived.
func (p *UsagePlan) LastBody() map[string]any {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.bodies) == 0 {
		return nil
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(p.bodies[len(p.bodies)-1]), &m); err != nil {
		return nil
	}
	return m
}

// Bodies returns every /v1/messages request body the stub has served, in
// order, each decoded into a map.
func (p *UsagePlan) Bodies() []map[string]any {
	p.mu.Lock()
	defer p.mu.Unlock()
	bodies := make([]map[string]any, 0, len(p.bodies))
	for _, raw := range p.bodies {
		var m map[string]any
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			continue
		}
		bodies = append(bodies, m)
	}
	return bodies
}

// nextUsage records the request body and answers the plan's next turn: the
// message id, which counts the request up, and the usage. The last plan
// value repeats once the list runs out, so a conversation whose compaction
// request arrives crosses the threshold on the turn the plan aims at and
// stays past it afterward.
//
// The id is per request, spelled with the request's count: deterministic,
// and distinct between replies. A client that anchors on a reply's usage
// groups the conversation by that id, and one shared id would read as one
// long turn.
//
// A request whose messages carry the compaction instructions ("CRITICAL:
// Respond with TEXT ONLY", tQt in the 2.1.x binaries) is answered with an
// analysis and a summary instead of the plan's reply: the compaction needs a
// summary it can parse, and the shape it asks for is the one it parses. The
// summary's text is distinctive so a test can find the compaction's answer.
func (p *UsagePlan) nextUsage(body map[string]any) (string, map[string]any) {
	raw, _ := json.Marshal(body)
	p.mu.Lock()
	p.bodies = append(p.bodies, string(raw))
	n := p.received
	p.received++
	p.mu.Unlock()

	if p.isCompaction(string(raw)) {
		return fmt.Sprintf("msg_stub_compact_%d", n), map[string]any{"input_tokens": 1, "output_tokens": 80, "summary": true}
	}

	tokens := 1
	if len(p.inputTokens) > 0 {
		tokens = p.inputTokens[len(p.inputTokens)-1]
		if n < len(p.inputTokens) {
			tokens = p.inputTokens[n]
		}
	}
	if p.overflowLimit > 0 && tokens > p.overflowLimit {
		message := strings.NewReplacer(
			"{tokens}", fmt.Sprint(tokens),
			"{limit}", fmt.Sprint(p.overflowLimit),
		).Replace(p.overflowMessage)
		return "", map[string]any{"overflow": message}
	}
	return fmt.Sprintf("msg_stub_%d", n), map[string]any{"input_tokens": tokens, "output_tokens": 1}
}

// NewServer returns a running stub server built from options. Callers must
// defer Close it.
func NewServer(opts ...ServerOption) *httptest.Server {
	var c serverConfig
	for _, opt := range opts {
		opt(&c)
	}
	h := handler(&c)
	if c.recorder != nil {
		h = c.recorder.wrap(h)
	}
	return httptest.NewServer(h)
}

// wrap records the body of each responses request, then restores it for h.
func (r *Recorder) wrap(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		if req.Method == http.MethodPost && req.URL.Path == "/v1/responses" {
			raw, _ := io.ReadAll(req.Body)
			req.Body = io.NopCloser(bytes.NewReader(raw))
			var body map[string]any
			if json.Unmarshal(raw, &body) == nil {
				r.mu.Lock()
				r.bodies = append(r.bodies, body)
				r.mu.Unlock()
			}
		}
		h(w, req)
	}
}

// handler serves the stub API. A nil models serves the default fixture.
func handler(c *serverConfig) http.HandlerFunc {
	var rejected atomic.Bool
	return func(w http.ResponseWriter, r *http.Request) {
		if c.requestLog != nil {
			c.requestLog(Request{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Authorization: r.Header.Get("Authorization")})
		}
		// POST /v1/cli/token is the device refresh. The real Switch serves it
		// without a bearer credential, because the request carries its own
		// ed25519 signature in the body and the Config API checks it, so it is
		// answered before the auth check below.
		if method, path := r.Method, r.URL.Path; method == http.MethodPost && path == "/v1/cli/token" {
			handleCLIToken(w, c)
			return
		}

		// GET /v1/cli/config reports where a person approves a device. The real
		// Switch serves it without a key too: the CLI asks before it holds one.
		if r.Method == http.MethodGet && r.URL.Path == "/v1/cli/config" {
			handleCLIConfig(w, c)
			return
		}

		// Auth check: require either Authorization: Bearer or x-api-key.
		if !hasAuth(r) || !hasAcceptedAuth(r, c) {
			writeJSON(w, http.StatusUnauthorized, map[string]any{
				"error": map[string]any{"message": "API key is required"},
			})
			return
		}

		path := r.URL.Path
		method := r.Method

		if method == http.MethodPost && inferencePaths[path] && !serveModel(w, r, c) {
			return
		}

		switch {
		case method == http.MethodGet && path == "/v1/models":
			if c.modelsStatus != 0 {
				writeJSON(w, c.modelsStatus, map[string]any{
					"error": map[string]any{"message": "models unavailable"},
				})
				return
			}
			if c.codexModels && r.URL.Query().Has("client_version") {
				handleCodexModels(w, c.models)
				return
			}
			handleModels(w, c.models)

		case method == http.MethodPost && path == "/v1/chat/completions":
			handleChatCompletions(w, r, c.toolLoop, c.usagePlan, c.chargePico)

		case method == http.MethodPost && path == "/v1/responses":
			if c.rejectFirstResponse && rejected.CompareAndSwap(false, true) {
				writeJSON(w, http.StatusUnauthorized, map[string]any{
					"error": map[string]any{"message": "token expired"},
				})
				return
			}
			handleResponses(w, r, c.usagePlan)

		case method == http.MethodPost && path == "/v1/messages":
			handleMessages(w, r, c.usagePlan)

		case method == http.MethodPost && path == "/v1/messages/count_tokens":
			writeJSON(w, http.StatusOK, map[string]any{"input_tokens": 1})

		case method == http.MethodGet && path == "/v1/responses/input_tokens":
			writeJSON(w, http.StatusOK, map[string]any{"input_tokens": 1})

		default:
			writeJSON(w, http.StatusNotFound, map[string]any{
				"error": map[string]any{"message": fmt.Sprintf("not found: %s %s", method, path)},
			})
		}
	}
}

// ApprovalURL is the approval page the stub reports: a non-routable host, so a
// window that opened it would reach nothing.
const ApprovalURL = "http://127.0.0.1:0/cli/authorize"

// handleCLIConfig answers the approval-page route: the fixed ApprovalURL, or a
// 404 when the stub models a Switch with no such route.
func handleCLIConfig(w http.ResponseWriter, c *serverConfig) {
	if c.noApprovalPage {
		writeJSON(w, http.StatusNotFound, map[string]any{
			"error": map[string]any{"message": "this Switch does not report an approval page"},
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"approval_url": ApprovalURL})
}

// handleCLIToken answers the device refresh. While pending it returns 404, the
// same "unknown device" the CLI polls through during enrollment. Approved
// returns 200 with a token: the fixed DeviceToken when the stub issues no
// short-lived tokens, otherwise a fresh short-lived one. The 600-second expiry
// and fixed reauth_by mirror the shape the Switch forwards from the Config API.
func handleCLIToken(w http.ResponseWriter, c *serverConfig) {
	if c.reauthAlways || (c.reauthFirst && c.reauthSent.CompareAndSwap(false, true)) {
		writeJSON(w, http.StatusUnauthorized, map[string]any{
			"error": map[string]any{"code": "REAUTH_REQUIRED", "message": "device sign-in deadline passed"},
		})
		return
	}
	if c.revokeFirst && c.revoked.CompareAndSwap(false, true) {
		writeJSON(w, http.StatusUnauthorized, map[string]any{
			"error": map[string]any{"code": "DEVICE_REVOKED", "message": "device revoked"},
		})
		return
	}
	if !c.deviceApproved || (c.approveAfter > 0 && c.refreshes.Add(1) < c.approveAfter) {
		writeJSON(w, http.StatusNotFound, map[string]any{
			"error": map[string]any{"code": "NOT_FOUND", "message": "unknown device"},
		})
		return
	}
	body := map[string]any{"device_token": DeviceToken, "expires_in": 600}
	if c.issuer != nil {
		body["device_token"] = c.issuer.Token(time.Now())
		body["expires_in"] = int(c.issuer.ttl / time.Second)
	}
	if deadline := deviceDeadline(c); deadline != "" {
		body["reauth_by"] = deadline
	}
	writeJSON(w, http.StatusOK, body)
}

// deviceDeadline is the reauth_by an approved refresh reports, and counts the
// refresh: the configured deadline, or a week past it from the refresh a
// re-approval option names.
func deviceDeadline(c *serverConfig) string {
	deadline := DeviceReauthBy
	if c.reauthBySet {
		deadline = c.reauthBy
	}
	n := c.approvals.Add(1)
	if c.laterAfter > 0 && n >= c.laterAfter && deadline != "" {
		if t, err := time.Parse(time.RFC3339, deadline); err == nil {
			deadline = t.Add(7 * 24 * time.Hour).Format(time.RFC3339)
		}
	}
	return deadline
}

func hasAuth(r *http.Request) bool {
	if h := r.Header.Get("Authorization"); strings.HasPrefix(h, "Bearer ") {
		return true
	}
	if k := r.Header.Get("x-api-key"); k != "" {
		return true
	}
	return false
}

// bearerOf is the credential a request presents, from either header the stub
// accepts.
func bearerOf(r *http.Request) string {
	if h := r.Header.Get("Authorization"); strings.HasPrefix(h, "Bearer ") {
		return strings.TrimPrefix(h, "Bearer ")
	}
	return r.Header.Get("x-api-key")
}

// hasAcceptedAuth reports whether a request carries a credential the stub
// accepts. With no mode every well-formed credential passes. With deviceOnly
// only the fixed device token does. With an issuer only a short-lived token
// the issuer minted and that has not expired does, so a session that keeps
// sending its first token stops once that token's life passes.
func hasAcceptedAuth(r *http.Request, c *serverConfig) bool {
	if c.issuer != nil {
		return c.issuer.accept(bearerOf(r), time.Now())
	}
	if !c.deviceOnly {
		return true
	}
	if h := r.Header.Get("Authorization"); h == "Bearer "+DeviceToken {
		return true
	}
	return r.Header.Get("x-api-key") == DeviceToken
}

// SpawnTrigger is the text that makes the stub answer a Codex turn with a call
// to its spawn_agent tool, and SpawnedTask is the message that call hands the
// subagent. The stub calls the tool once: the turn that follows its output gets
// the plain reply.
const (
	SpawnTrigger = "stub-spawn-agent"
	SpawnedTask  = "stub-child-task"

	// SpawnGeneralTrigger asks Claude Code for a general-purpose subagent,
	// which has no model of its own, where SpawnTrigger asks for Explore, whose
	// model is the small one.
	SpawnGeneralTrigger = "stub-spawn-general-agent"
)

// wantsSpawnAgent reports whether a Responses request is the one that asks the
// stub to spawn a subagent: its input holds the trigger and no tool call has
// been made yet, so the stub spawns once and the subagent's own request, which
// carries only the spawned task, gets the plain reply.
func wantsSpawnAgent(body map[string]any) bool {
	input, _ := body["input"].([]any)
	triggered := false
	for _, raw := range input {
		item, _ := raw.(map[string]any)
		switch kind, _ := item["type"].(string); kind {
		case "function_call", "function_call_output":
			return false
		}
		if role, _ := item["role"].(string); role == "user" && messageContains(item, SpawnTrigger) {
			triggered = true
		}
	}
	return triggered
}

// spawnedAgentToWaitFor returns the id of the subagent the stub spawned, when
// the request holds the spawn's output and no wait yet. The stub then waits for
// the subagent, so a codex exec run lasts until the subagent has made its own
// request.
func spawnedAgentToWaitFor(body map[string]any) string {
	input, _ := body["input"].([]any)
	var agentID string
	for _, raw := range input {
		item, _ := raw.(map[string]any)
		switch kind, _ := item["type"].(string); kind {
		case "function_call":
			if name, _ := item["name"].(string); name == "wait_agent" {
				return ""
			}
		case "function_call_output":
			if id, _ := item["call_id"].(string); id != "call_stub_spawn" {
				continue
			}
			output, _ := item["output"].(string)
			var spawned struct {
				AgentID string `json:"agent_id"`
			}
			if json.Unmarshal([]byte(output), &spawned) == nil {
				agentID = spawned.AgentID
			}
		}
	}
	return agentID
}

// requestBody reads and JSON-decodes the request body into a map.
// Returns nil if the body is empty or not valid JSON (callers handle nil).
func requestBody(r *http.Request) map[string]any {
	body, err := io.ReadAll(r.Body)
	if err != nil || len(body) == 0 {
		return nil
	}
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		return nil
	}
	return m
}

// offersTools reports whether a chat request lists at least one tool.
func offersTools(body map[string]any) bool {
	tools, _ := body["tools"].([]any)
	return len(tools) > 0
}

// wantsToolCall reports whether any user message contains "stub-tool".
//
// Every user message is scanned, not just the last one: a harness appends
// context injections (an environment block, a system reminder) as further
// user-role messages after the prompt, and a trigger word in the prompt must
// still fire through them.
func wantsToolCall(body map[string]any) bool {
	if body == nil {
		return false
	}
	msgs, ok := body["messages"].([]any)
	if !ok {
		return false
	}
	for _, msg := range msgs {
		m, ok := msg.(map[string]any)
		if !ok {
			continue
		}
		role, _ := m["role"].(string)
		if role != "user" {
			continue
		}
		if messageContains(m, "stub-tool") {
			return true
		}
	}
	return false
}

// messageContains checks if a message's content field contains the substring.
func messageContains(m map[string]any, sub string) bool {
	content := m["content"]
	switch v := content.(type) {
	case string:
		return strings.Contains(v, sub)
	case []any:
		for _, block := range v {
			if bm, ok := block.(map[string]any); ok {
				if text, ok := bm["text"].(string); ok && strings.Contains(text, sub) {
					return true
				}
			}
		}
	}
	return false
}

// wantsStream reports whether the request has stream:true.
func wantsStream(body map[string]any) bool {
	if body == nil {
		return false
	}
	s, ok := body["stream"].(bool)
	return ok && s
}

// handleCodexModels answers Codex's discovery call in the shape it decodes:
// every field Codex requires on a ModelInfo, and nothing it would reject.
func handleCodexModels(w http.ResponseWriter, models []map[string]any) {
	entries := make([]map[string]any, 0, len(models))
	for i, m := range models {
		id, _ := m["id"].(string)
		entries = append(entries, map[string]any{
			"slug":                         id,
			"display_name":                 id,
			"supported_reasoning_levels":   []any{},
			"shell_type":                   "default",
			"visibility":                   "list",
			"supported_in_api":             true,
			"priority":                     i,
			"support_verbosity":            false,
			"truncation_policy":            map[string]any{"mode": "tokens", "limit": 10000},
			"experimental_supported_tools": []any{},
			"base_instructions":            "You are a coding agent.",
			"context_window":               272000,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"models": entries})
}

func handleModels(w http.ResponseWriter, models []map[string]any) {
	if models != nil {
		writeJSON(w, http.StatusOK, map[string]any{"object": "list", "data": models})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{"object": "list", "data": defaultModels()})
}

// defaultModels is the fixture a stub without its own list serves.
//
// The Switch reports per-entry input modalities here, and omits the field on
// some entries. Both shapes are in the fixture on purpose: an entry without
// input_modalities is unknown, not text-only, and the launcher's capability
// parse has to keep telling the two apart. "file" is the Switch's document
// modality, separate from "image", so it gets its own entry.
func defaultModels() []map[string]any {
	return []map[string]any{
		{
			"id":                "prizmal/stub",
			"input_modalities":  []string{"text"},
			"output_modalities": []string{"text"},
		},
		{
			"id":                "prizmal/stub-vision",
			"input_modalities":  []string{"text", "image"},
			"output_modalities": []string{"text"},
		},
		{
			"id":                "prizmal/stub-file",
			"input_modalities":  []string{"text", "file"},
			"output_modalities": []string{"text"},
		},
		{"id": "prizmal/stub-unknown"},
	}
}

// isSummaryReply reports whether reply is the answer a compaction request gets.
func isSummaryReply(reply string, plan *UsagePlan) bool {
	if plan != nil {
		return reply == plan.summaryText()
	}
	return reply == SummaryReply
}

// planned answers a chat-completions or responses request from the usage plan:
// the reply text, the input tokens to report, and a refusal message when the
// plan refuses the request. Without a plan the reply is Reply and the count 1.
func planned(plan *UsagePlan, body map[string]any) (reply string, tokens int, refusal string) {
	if plan == nil {
		return Reply, 1, ""
	}
	_, usage := plan.nextUsage(body)
	if message, ok := usage["overflow"].(string); ok {
		return "", 0, message
	}
	tokens, _ = usage["input_tokens"].(int)
	if isSummary, _ := usage["summary"].(bool); isSummary {
		return plan.summaryText(), tokens, ""
	}
	return Reply, tokens, ""
}

func handleChatCompletions(w http.ResponseWriter, r *http.Request, loop *toolScript, plan *UsagePlan, chargePico int64) {
	body := requestBody(r)
	reply, tokens, refusal := planned(plan, body)
	if refusal != "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{
			"message": refusal, "type": "invalid_request_error", "code": "context_length_exceeded",
		}})
		return
	}
	toolCall := wantsToolCall(body)
	stream := wantsStream(body)

	// A Pi tool loop answers a bash call that sleeps, so the session's next
	// request lands after the sleep. A test uses it to spread a session's
	// requests over more than one short device-token life.
	toolName := "stub_tool"
	toolArgs := "{}"
	// A compaction request is answered with the summary, so it takes no step.
	// Nor does a request that offers no tools, such as a harness's title
	// request: a real model cannot call a tool it was not offered.
	if loop != nil && !isSummaryReply(reply, plan) && offersTools(body) {
		if step, again := loop.next(); again {
			toolCall = true
			toolName = step.Name
			toolArgs = step.Args
		}
	}

	if stream {
		flusher, ok := startSSE(w)
		if !ok {
			return
		}

		// Each chunk carries the id, object and model a client checks, and
		// the last one carries finish_reason and usage: pi fails a stream
		// that ends without a finish_reason.
		chunk := func(delta map[string]any, finish any) map[string]any {
			return map[string]any{
				"id":      "chatcmpl_stub",
				"object":  "chat.completion.chunk",
				"created": 0,
				"model":   "prizmal/stub",
				"choices": []map[string]any{{"index": 0, "delta": delta, "finish_reason": finish}},
			}
		}
		finish := "stop"
		if toolCall {
			finish = "tool_calls"
			writeSSE(w, flusher, chunk(map[string]any{
				"role": "assistant",
				"tool_calls": []map[string]any{{
					"index":    0,
					"id":       "call_stub",
					"type":     "function",
					"function": map[string]any{"name": toolName, "arguments": toolArgs},
				}},
			}, nil))
		} else {
			writeSSE(w, flusher, chunk(map[string]any{"role": "assistant", "content": reply}, nil))
		}
		last := chunk(map[string]any{}, finish)
		usage := map[string]any{"prompt_tokens": tokens, "completion_tokens": 1, "total_tokens": tokens + 1}
		if chargePico > 0 && !toolCall {
			usage["charged_total_pico"] = chargePico
			usage["cost"] = float64(chargePico) / 1e12
		}
		last["usage"] = usage
		writeSSE(w, flusher, last)
		_, _ = fmt.Fprintf(w, "data: [DONE]\n\n")
		flusher.Flush()
		return
	}

	message := map[string]any{"role": "assistant", "content": reply}
	finish := "stop"
	if toolCall {
		finish = "tool_calls"
		message = map[string]any{
			"role": "assistant",
			"tool_calls": []map[string]any{{
				"id":       "call_stub",
				"type":     "function",
				"function": map[string]any{"name": toolName, "arguments": toolArgs},
			}},
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"id":      "chatcmpl_stub",
		"object":  "chat.completion",
		"model":   "prizmal/stub",
		"choices": []map[string]any{{"index": 0, "message": message, "finish_reason": finish}},
		"usage":   map[string]any{"prompt_tokens": tokens, "completion_tokens": 1, "total_tokens": tokens + 1},
	})
}

func handleResponses(w http.ResponseWriter, r *http.Request, plan *UsagePlan) {
	body := requestBody(r)
	reply, tokens, refusal := planned(plan, body)
	if refusal != "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{
			"message": refusal, "type": "invalid_request_error", "code": "context_length_exceeded",
		}})
		return
	}
	toolCall := wantsToolCall(body)
	spawn := wantsSpawnAgent(body)

	item := map[string]any{
		"type":   "message",
		"id":     "msg_stub",
		"status": "completed",
		"role":   "assistant",
		"content": []map[string]any{{
			"type":        "output_text",
			"text":        reply,
			"annotations": []any{},
		}},
	}
	if toolCall {
		item = map[string]any{
			"type":      "function_call",
			"id":        "fc_stub",
			"call_id":   "call_stub",
			"status":    "completed",
			"name":      "stub_tool",
			"arguments": "{}",
		}
	}
	if agentID := spawnedAgentToWaitFor(body); agentID != "" {
		item = map[string]any{
			"type":      "function_call",
			"id":        "fc_stub_wait",
			"call_id":   "call_stub_wait",
			"status":    "completed",
			"namespace": "multi_agent_v1",
			"name":      "wait_agent",
			"arguments": `{"targets":["` + agentID + `"],"timeout_ms":30000}`,
		}
		toolCall = true
	}
	if spawn {
		// Codex's multi-agent tool: a function in the multi_agent_v1 namespace.
		item = map[string]any{
			"type":      "function_call",
			"id":        "fc_stub_spawn",
			"call_id":   "call_stub_spawn",
			"status":    "completed",
			"namespace": "multi_agent_v1",
			"name":      "spawn_agent",
			"arguments": `{"message":"` + SpawnedTask + `"}`,
		}
		toolCall = true
	}
	response := map[string]any{
		"id":     "resp_stub",
		"object": "response",
		"status": "completed",
		"model":  "prizmal/stub",
		"output": []map[string]any{item},
		"usage":  map[string]any{"input_tokens": tokens, "output_tokens": 1, "total_tokens": tokens + 1},
	}

	if !wantsStream(body) {
		writeJSON(w, http.StatusOK, response)
		return
	}

	flusher, ok := startSSE(w)
	if !ok {
		return
	}
	// Codex reads a turn as finished only on response.completed, and takes the
	// output items from response.output_item.done, so both are sent. The text
	// deltas are what a harness prints while the turn streams.
	created := map[string]any{}
	for k, v := range response {
		created[k] = v
	}
	created["status"] = "in_progress"
	created["output"] = []any{}
	writeSSEEvent(w, flusher, "response.created", map[string]any{"type": "response.created", "response": created})
	writeSSEEvent(w, flusher, "response.output_item.added", map[string]any{"type": "response.output_item.added", "output_index": 0, "item": item})
	if !toolCall {
		writeSSEEvent(w, flusher, "response.output_text.delta", map[string]any{
			"type": "response.output_text.delta", "item_id": "msg_stub", "output_index": 0, "content_index": 0, "delta": reply,
		})
		writeSSEEvent(w, flusher, "response.output_text.done", map[string]any{
			"type": "response.output_text.done", "item_id": "msg_stub", "output_index": 0, "content_index": 0, "text": reply,
		})
	}
	writeSSEEvent(w, flusher, "response.output_item.done", map[string]any{"type": "response.output_item.done", "output_index": 0, "item": item})
	writeSSEEvent(w, flusher, "response.completed", map[string]any{"type": "response.completed", "response": response})
}

// startSSE sets the event-stream headers. It reports false, after answering
// with an error, when the writer cannot flush.
func startSSE(w http.ResponseWriter) (http.Flusher, bool) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": map[string]any{"message": "streaming not supported"}})
		return nil, false
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	return flusher, true
}

// handleMessages answers the Anthropic dialect. With a usage plan installed,
// each served request records its body for the test and carries the plan's
// next input_tokens, so the conversation's token count moves the way the test
// aims it.
func handleMessages(w http.ResponseWriter, r *http.Request, plan *UsagePlan) {
	body := requestBody(r)
	tool := messagesToolUse(body)
	toolCall := tool != nil
	stream := wantsStream(body)

	// The unified status header the real Switch sends, so a client that reads it
	// draws the funded-tenant screen.
	w.Header().Set("anthropic-ratelimit-unified-status", "allowed")

	// Each served reply carries its own message id. A client that anchors on
	// a reply's usage (Claude Code's token counter) groups the conversation
	// by the reply id, and two replies with one id read as one long turn.
	id := "msg_stub"
	usage := map[string]any{"input_tokens": 1, "output_tokens": 1}
	replyText := Reply
	if plan != nil {
		id, usage = plan.nextUsage(body)
		if message, ok := usage["overflow"].(string); ok {
			writeJSON(w, http.StatusBadRequest, map[string]any{
				"type":  "error",
				"error": map[string]any{"type": "invalid_request_error", "message": message},
			})
			return
		}
		if isSummary, _ := usage["summary"].(bool); isSummary {
			usage = map[string]any{"input_tokens": 1, "output_tokens": 80}
			replyText = plan.summaryText()
		}
	}

	if stream {
		flusher, ok := startSSE(w)
		if !ok {
			return
		}

		// The full Anthropic event sequence: a harness assembles the text
		// block between content_block_start and content_block_stop, and reads
		// the stop reason from message_delta.
		writeSSEEvent(w, flusher, "message_start", map[string]any{
			"type": "message_start",
			"message": map[string]any{
				"id":            id,
				"type":          "message",
				"role":          "assistant",
				"model":         "prizmal/stub",
				"content":       []any{},
				"stop_reason":   nil,
				"stop_sequence": nil,
				"usage":         map[string]any{"input_tokens": 1, "output_tokens": 0},
			},
		})
		start := contentBlockStart(tool)
		writeSSEEvent(w, flusher, "content_block_start", start)
		writeSSEEvent(w, flusher, "content_block_delta", contentBlockDelta(tool, replyText))
		writeSSEEvent(w, flusher, "content_block_stop", map[string]any{"type": "content_block_stop", "index": 0})
		writeSSEEvent(w, flusher, "message_delta", map[string]any{
			"type":  "message_delta",
			"delta": map[string]any{"stop_reason": "end_turn", "stop_sequence": nil},
			"usage": usage,
		})
		writeSSEEvent(w, flusher, "message_stop", map[string]any{"type": "message_stop"})
		return
	}

	// The tool answer rides the same shapes the other dialects reply with, and
	// carries stop_reason tool_use in the non-streamed body: a harness reads
	// the stop reason to decide whether to run the tool and continue the turn.
	stopReason := "end_turn"
	if toolCall {
		stopReason = "tool_use"
	}

	content := []map[string]any{{"type": "text", "text": replyText}}
	if toolCall {
		content = []map[string]any{{"type": "tool_use", "id": "toolu_stub", "name": tool.name, "input": tool.input}}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"id":          id,
		"type":        "message",
		"role":        "assistant",
		"model":       "prizmal/stub",
		"content":     content,
		"stop_reason": stopReason,
		"usage":       usage,
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// contentBlockStart is the content_block_start event's value: a tool_use block
// when the request asked for a tool, else the text block.
func contentBlockStart(tool *toolUse) map[string]any {
	if tool != nil {
		return map[string]any{
			"type":          "content_block_start",
			"index":         0,
			"content_block": map[string]any{"type": "tool_use", "id": "toolu_stub", "name": tool.name, "input": map[string]any{}},
		}
	}
	return map[string]any{
		"type":          "content_block_start",
		"index":         0,
		"content_block": map[string]any{"type": "text", "text": ""},
	}
}

// contentBlockDelta is the content_block_delta event's value: the tool input
// as a partial JSON delta when the request asked for a tool, else the reply
// as a text delta. replyText replaces the default reply, which the summary
// answer of a usage plan sets.
func contentBlockDelta(tool *toolUse, replyText string) map[string]any {
	if tool != nil {
		input, _ := json.Marshal(tool.input)
		return map[string]any{
			"type":  "content_block_delta",
			"index": 0,
			"delta": map[string]any{"type": "input_json_delta", "partial_json": string(input)},
		}
	}
	return map[string]any{
		"type":  "content_block_delta",
		"index": 0,
		"delta": map[string]any{"type": "text_delta", "text": replyText},
	}
}

// toolUse is the tool call the stub answers a Messages request with.
type toolUse struct {
	name  string
	input map[string]any
}

// messagesToolUse returns the tool call the request asks the stub for, or nil
// for a plain reply. "stub-tool" in a user message asks for a call to a tool
// that does not exist. SpawnTrigger asks for Claude Code's Agent tool, once: a
// request that already holds a tool call gets the plain reply, and so does the
// subagent's own request, which carries only the spawned task.
func messagesToolUse(body map[string]any) *toolUse {
	if agent := messagesSpawn(body); agent != "" {
		return &toolUse{name: "Agent", input: map[string]any{
			"description":   "stub subagent",
			"prompt":        SpawnedTask,
			"subagent_type": agent,
		}}
	}
	if wantsToolCall(body) {
		return &toolUse{name: "stub_tool", input: map[string]any{}}
	}
	return nil
}

// messagesSpawn returns the subagent type the request asks the stub to spawn,
// or "" when it asks for none.
func messagesSpawn(body map[string]any) string {
	msgs, _ := body["messages"].([]any)
	agent := ""
	for _, raw := range msgs {
		m, _ := raw.(map[string]any)
		if blocks, ok := m["content"].([]any); ok {
			for _, block := range blocks {
				b, _ := block.(map[string]any)
				if kind, _ := b["type"].(string); kind == "tool_use" || kind == "tool_result" {
					return ""
				}
			}
		}
		if role, _ := m["role"].(string); role == "user" {
			switch {
			case messageContains(m, SpawnGeneralTrigger):
				agent = "general-purpose"
			case messageContains(m, SpawnTrigger):
				agent = "Explore"
			}
		}
	}
	return agent
}

func writeSSE(w http.ResponseWriter, flusher http.Flusher, v any) {
	data, _ := json.Marshal(v)
	_, _ = fmt.Fprintf(w, "data: %s\n\n", data)
	flusher.Flush()
}

func writeSSEEvent(w http.ResponseWriter, flusher http.Flusher, eventType string, v any) {
	data, _ := json.Marshal(v)
	_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", eventType, data)
	flusher.Flush()
}

// inferencePaths are the routes that run a model, so the routes the stub
// refuses an unknown model name on.
var inferencePaths = map[string]bool{
	"/v1/responses":             true,
	"/v1/chat/completions":      true,
	"/v1/messages":              true,
	"/v1/messages/count_tokens": true,
}

// tierFamilies are the Claude tiers a model can hold, the set the
// Switch maps a Claude vendor id onto.
var tierFamilies = []string{"opus", "sonnet", "haiku", "fable", "mythos"}

// serveModel checks the model name of an inference request the way the Switch
// will: the name must be a model the catalog lists, or an alias. `default` is
// not a name. It records the
// verdict, answers a refusal with HTTP 400 and a model_not_found error, and
// reports whether the request may go on.
//
// The aliases are the ones the Switch resolves: a generic tier's own name
// (frontier, core, flash, premier) and the legacy claude-tier-<tier> for a tier
// some catalog entry holds, and any claude-<tier>... vendor id of that tier.
// The vendor-id prefix is deliberately broad: the Switch maps every
// claude-<tier>... id to the tier's alias, so it serves any such id for a held
// tier, and the stub does the same. A tier no entry holds has no alias, so its
// names are refused.
func serveModel(w http.ResponseWriter, r *http.Request, c *serverConfig) bool {
	raw, _ := io.ReadAll(r.Body)
	r.Body = io.NopCloser(bytes.NewReader(raw))
	var body struct {
		Model string `json:"model"`
	}
	_ = json.Unmarshal(raw, &body)

	ok := c.routable(body.Model)
	if c.recorder != nil {
		var decoded map[string]any
		_ = json.Unmarshal(raw, &decoded)
		c.recorder.noteModel(ModelCall{Path: r.URL.Path, Model: body.Model, Served: ok, Body: decoded})
	}
	if ok {
		return true
	}
	message := fmt.Sprintf("model_not_found: the model %q is not a listed model or an alias", body.Model)
	if body.Model == "" {
		message = "model_not_found: the request names no model"
	}
	if strings.HasPrefix(r.URL.Path, "/v1/messages") {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"type":  "error",
			"error": map[string]any{"type": "invalid_request_error", "code": "model_not_found", "message": message},
		})
		return false
	}
	writeJSON(w, http.StatusBadRequest, map[string]any{
		"error": map[string]any{"type": "invalid_request_error", "code": "model_not_found", "param": "model", "message": message},
	})
	return false
}

// routable reports whether name resolves to a model: with at most one
// trailing [1m], it is a listed id or an alias of a held tier.
func (c *serverConfig) routable(name string) bool {
	if len(name) > len("[1m]") && strings.EqualFold(name[len(name)-len("[1m]"):], "[1m]") {
		name = name[:len(name)-len("[1m]")]
	}
	if name == "" {
		return false
	}
	models := c.models
	if models == nil {
		models = defaultModels()
	}
	held := map[string]bool{}
	for _, m := range models {
		id, _ := m["id"].(string)
		if strings.TrimSuffix(id, "[1m]") == name {
			return true
		}
		if tier, _ := m["tier"].(string); tier != "" {
			held[tier] = true
		}
		if list, _ := m["tiers"].([]string); list != nil {
			for _, tier := range list {
				held[tier] = true
			}
		}
	}
	// A generic tier's alias is the tier's own name.
	for _, tier := range genericTiers {
		if held[tier] && name == tier {
			return true
		}
	}
	for _, tier := range tierFamilies {
		// The legacy alias routes for a model that serves the legacy tier.
		if held[tier] && name == "claude-tier-"+tier {
			return true
		}
		// A vendor id routes to whichever alias of its family a config holds.
		vendor := strings.HasPrefix(name, "claude-"+tier)
		if vendor && (held[tier] || held[genericOfFamily[tier]]) {
			return true
		}
	}
	return false
}

// genericTiers are the tier names the Switch reports and routes as aliases.
var genericTiers = []string{"frontier", "core", "flash", "premier"}

// genericOfFamily is the Switch's vendor map retargeted to the generic tiers:
// a claude-<family>... id routes to the model serving the family's tier.
var genericOfFamily = map[string]string{"opus": "frontier", "sonnet": "core", "haiku": "flash", "fable": "premier"}
