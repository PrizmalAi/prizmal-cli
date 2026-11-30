package claude

import (
	"strconv"
	"strings"
)

// A launch states the context window to Claude Code in two variables, because
// the two answer different questions.
//
// CLAUDE_CODE_MAX_CONTEXT_TOKENS states the window itself: the size Claude Code
// assumes when it has to place a model name its catalogue does not carry, which
// is every name a launch spells. CLAUDE_CODE_AUTO_COMPACT_WINDOW states the
// threshold at which the session compacts.
//
// Both are needed. Claude Code takes the smaller of the model's window and the
// auto-compact value, so the threshold variable lowers a window and never
// raises one. A model name that resolves to a 200k window stays at 200k however
// small the threshold is set, and a session past it stalls without compacting.
//
// Neither the [1m] suffix nor the threshold covers the resumed case, which is
// where a 200k window was seen on a 1M model. Claude Code resolves a session's
// window from the model name it is running, and a resumed session runs the name
// recorded in its transcript, not the one the launch passes in --model. A
// transcript written before a name carried [1m] replays the bare name, that
// name is not in Claude Code's catalogue, and the session resolves to 200k
// while its --model flag says 1M.
//
// A launch's own modelPicker rows and modelOverrides do map that bare name
// when they carry it: Claude Code matches a row or an override value with the
// [1m] suffix removed, and the row's behavesAs supplies the window. Measured:
// a resumed "premier" with a row for "premier[1m]" and a fable behavesAs ran
// at 1M, and the same row without behavesAs ran at 200k. The launches they do
// not cover are the ones that matter here: a launch whose GET /v1/models
// failed carries no rows and no overrides at all (a 5s timeout is enough), and
// a name with no row for it is in the same position. Measured through the
// launcher with the catalog route answering 500, a resumed "premier" ran at
// 200000 and at 1000000 once this variable states the window.
//
// Measured on Claude Code 2.1.322 and 2.1.283 against a stub Switch, a session
// recorded as "premier" and resumed with --model 'premier[1m]' reported a
// 200000-token window for premier, and 1000000 once
// CLAUDE_CODE_MAX_CONTEXT_TOKENS stated it. CLAUDE_CODE_AUTO_COMPACT_WINDOW
// alone left it at 200000. Claude Code's own warning names the variable for
// this case: for a model its catalogue lacks it says to append [1m] for 1M
// "or set CLAUDE_CODE_MAX_CONTEXT_TOKENS to its real window".

// claudeMaxContextWindowEnv names the variable that states a model's window
// itself.
const claudeMaxContextWindowEnv = "CLAUDE_CODE_MAX_CONTEXT_TOKENS"

// claudeCompactWindowEnv names the variable that states the threshold Claude
// Code compacts at. It is what turns the resolver's source from "auto" into
// "env": for that source Claude Code's threshold check returns early, so
// without the variable a session never compacts on its own and grows until the
// endpoint refuses it.
const claudeCompactWindowEnv = "CLAUDE_CODE_AUTO_COMPACT_WINDOW"

// claudeWindow is the window the launch states, for every model it can route
// to, in both variables. It is stated, not learned: the catalog entry the CLI
// parses carries no context length for any entry (launch.SwitchCatalogEntry
// reads id, input_modalities, tier and description), so nothing in the tree can
// learn the real one, and every model the Switch serves today has the 1M window
// the [1m] suffix already claims. Claude Code takes a window the gateway
// declares ahead of this variable, so a Switch entry that declares one still
// wins.
//
// Claude Code then compacts at its own threshold, 13000 tokens under the
// window less the 20000-token output budget, which is 967000 counted tokens
// for 1M. A refusal from the endpoint that Claude Code recognizes as "prompt
// is too long" also starts a compaction, whatever the window's source.
const claudeWindow = 1_000_000

// claudeWindowValue returns the value the child gets for one of the window
// variables. An operator who exports a smaller positive window keeps it, since
// a smaller window only compacts sooner. Anything else, whether unset, empty,
// not a number, zero, negative or larger than the launch's window, becomes the
// launch's window.
func claudeWindowValue(inherited string) string {
	if n, err := strconv.Atoi(strings.TrimSpace(inherited)); err == nil && n > 0 && n < claudeWindow {
		return strconv.Itoa(n)
	}
	return strconv.Itoa(claudeWindow)
}
