# Prizmal CLI

One command to launch a supported coding-agent harness — Claude Code, Codex, OpenCode, Pi, Cline, Kilo Code — configured to talk to the **Prizmal Switch**.

## Quick start

```bash
prizmal login     # sign in, so no key is needed
prizmal claude    # launch one harness
```

Claude Code is one harness of six. `prizmal` alone lists them all, and [Supported integrations](#supported-integrations) names each with its doc. If `prizmal` is not on your PATH, install it first: [Install](#install).

## What it does

`prizmal` launches any coding-agent harness against the Prizmal Switch. Per harness it knows how to:

- **discover** the harness binary (PATH, `~/.local/bin`, npm/uv/bun locations) and **auto-install** it when missing,
- **inject your provider** via the mechanism each harness supports:
  - env vars (`ANTHROPIC_BASE_URL`, `OPENAI_API_KEY`, …),
  - config-file surgery with backup + `--restore` (Cline; `--persist` writes a Pi provider into `models.json`); these files set the endpoint and model, and the key goes on the environment,
  - command-line overrides (Codex `-c`), which write no file,
  - inline config JSON (OpenCode),
- **launch** the harness as a child process with your model selected.

## Install

With Homebrew:

```bash
brew install PrizmalAi/tap/prizmal
```

With Go:

```bash
go install github.com/PrizmalAi/prizmal-cli/cmd/prizmal@latest
```

`go install` writes the binary to `$GOBIN`, or to `$(go env GOPATH)/bin` (`~/go/bin` by default) when `GOBIN` is unset. If your shell then answers `prizmal: command not found`, add that directory to your `PATH`:

```bash
echo 'export PATH="$PATH:$(go env GOPATH)/bin"' >> ~/.bashrc
```

Or build from source:

```bash
git clone https://github.com/PrizmalAi/prizmal-cli
cd prizmal-cli
go build ./cmd/prizmal
```

On first run, `prizmal` offers two ways to sign in: approve this machine in your browser, or paste an API key (see [Credentials](#credentials)).

## Updates

Before a launch, `prizmal` checks once a day for a newer release. It asks the Switch you use which release your account may be offered, and sends your switch key or device token when it holds one. In a terminal, a menu offers to upgrade through the tool that installed it, Homebrew or `go install`. From a script, or with `--yes`, `prizmal` prints a warning and continues. A copy built from source or unpacked from an archive prints a warning, then a menu to continue or exit.

`prizmal --version` answers the other half of the question. The version line stays exactly as it is, and when the Switch offers a newer release the command adds a notice on stderr that names the release and how to get it. It asks every time, because it answers a question asked now, runs no menu, and leaves the launch's record alone. The same two switches turn it off.

To turn the check off, set `"check_updates": false` in `~/.prizmal/config.json`, or export `PRIZMAL_NO_UPDATE_CHECK=1`.

## Harness arguments

To add arguments to every launch of a harness, put them in a `harnesses` section of `~/.prizmal/config.json`, keyed by the name you type after `prizmal`:

```json
{
  "harnesses": {
    "claude": { "args": "--allow-dangerously-skip-permissions" }
  }
}
```

`args` is one string, split like a shell line, so quotes keep a value together. `prizmal` doesn't check the arguments against the harness. A flag you already pass on the command line wins, and `prizmal` doesn't add the configured copy.

## Profiles

A machine that talks to two Switches keeps one profile per Switch, in the same file. `--profile`, then `$PRIZMAL_PROFILE`, then `active_profile`, then the default profile choose which one a command runs:

```bash
prizmal profile list                 # every profile, the active one starred
prizmal profile use staging          # make staging the active profile
prizmal --profile staging claude     # staging, for this command only
```

The default profile is the top level of `~/.prizmal/config.json`, so a machine that never adds one behaves exactly as it does now. A named profile lives under `profiles`, names its own `base_url`, and holds one credential: an `api_key` in the same plain, env or command form the default profile accepts, or `device_login` for a device key and token of its own. It also carries its own `default_model` and `harnesses`: nothing is inherited, so the same JSON that describes a machine today describes one profile.

```json
{
  "version": 1,
  "base_url": "https://api.prizmal.ai",
  "api_key": "sk-plain-text",
  "active_profile": "staging",
  "profiles": {
    "staging": {
      "base_url": "https://api.staging.prizmal.ai",
      "api_key": {"env": "STAGING_SWITCH_KEY"},
      "default_model": "claude-tier-sonnet"
    }
  }
}
```

A profile whose entry is `device_login` keeps its key and token under `~/.prizmal/profiles/<name>/`, so each Switch has its own device identity and its own token cache. `prizmal login --profile staging --url https://api.staging.prizmal.ai` creates the profile when it does not exist and enrolls the device for that Switch. `prizmal profile remove NAME` deletes the entry and leaves the device files in place, printing their path: deleting an enrolled credential is your call.

A named profile reads only its own credential. Its device login keeps `device.key` and `token.json` under `~/.prizmal/profiles/NAME/`. `--api-key` is refused and `$PRIZMAL_SWITCH_KEY` is not read while one runs, so a key exported for one deployment cannot authenticate a launch aimed at another. The `api_key` field's env form reads that variable and nothing else: when it is unset, the launch stops rather than falling back to another key. `--url` and `$PRIZMAL_SWITCH_URL` must name the profile's own `base_url`, and a value that names another Switch is refused with both URLs named. The default profile keeps every override, so `prizmal --profile default --url https://api.example.test claude` is how a launch reaches another Switch with them.

A launch pins the profile it selected in the harness environment as `PRIZMAL_PROFILE`, so the credential helper it spawns resolves the same profile after you switch the active one. `prizmal profile use default` removes `active_profile`, because the default profile is what its absence means.

## Credentials

You do not need a key: `prizmal login` authorizes this machine, and a launch uses that credential. Choose by where you run `prizmal`:

- **Device login** fits a laptop, where a browser is at hand. No secret is typed here.
- **A switch key** fits CI and servers, where there is no browser. It does not expire.

### Where credentials live

Everything sits in `~/.prizmal`, mode `0700`.

| File | Mode | What it holds |
|---|---|---|
| `config.json` | `0600` | The switch key of each profile, in plain text by default. `api_key` also takes `{"env": "NAME"}` or `{"command": "..."}` |
| `device.key` | `0600` | The profile's private key: `~/.prizmal/device.key`, or `profiles/NAME/` for a named one. It never leaves this machine |
| `token.json` | `0600` | The profile's device token: a bearer credential, 10 minutes by default |

### Device login

```bash
prizmal login
```

`prizmal login` generates an ed25519 key pair in the selected profile's directory, prints a URL and a fingerprint, and waits. Press Enter to open your browser, or open the printed URL on any machine with a browser: there is no localhost listener, so this works over SSH and on a box with no browser. On the consent page you confirm the fingerprint and pick a model. Then choose Allow. The CLI polls until your tenant approves the device and stores the first device token beside the key.

`--profile NAME` signs that profile in, creating it when the file does not hold it; a new profile needs `--url` or `$PRIZMAL_SWITCH_URL`. A profile that holds a switch key refuses a login: one profile holds one credential kind.

An enrolled device key replaces `$PRIZMAL_SWITCH_KEY` and the config file's `api_key` on every launch that can refresh one, unless you pass `--api-key`.

Once your tenant approves a device, a launch uses it automatically. `prizmal claude` runs with an `apiKeyHelper` that refreshes the device token, so a session keeps working across a laptop sleep and doesn't need a restart. `prizmal codex` does the same through a command-backed provider `auth`, and runs the helper again after a 401.

A device's sign-in can carry a deadline, which the Switch sets. A launch warns you under 24 hours before it. After it passes, a terminal launch shows the Sign in picker: sign in with your browser to re-approve the device, paste a key, or use a switch key you already set. A named profile's picker offers the browser alone. A script falls back to a switch key it holds, or stops when there is none.

`prizmal login` again re-approves the same device key, which renews an expired sign-in. While the device is still approved it says so with the deadline, prints no link and exits 0. To push the deadline back before then, run `prizmal login --reapprove`: it prints the approval link and waits until the deadline has moved, and the link still needs a browser to confirm it. A sign-in with no deadline has nothing to extend. A revoked device never works again; `prizmal login` then asks whether to back the key up to a timestamped file next to it, makes a new key, and approves that. With no terminal, it backs the key up without asking and prints where it went.

`prizmal auth status` prints the deadline without contacting the Switch: it reads the local device key and token cache, sends no request and opens no browser, so a script may run it at any time without starting a re-approval. It exits 0 when the device is approved, 2 when the sign-in expired or the machine has no approved device sign-in, and 3 when it cannot read the state. `--json` prints one object with `state` (`approved`, `expired` or `not_signed_in`), `approved_until` as an RFC 3339 UTC time (null when the directory manages the sign-in), and `seconds_remaining`, negative once the deadline has passed.

A device token is a bearer credential that expires after the lifetime the Switch reports, 10 minutes by default, and the Switch binds it to one tenant. The private key never leaves the machine. The next refresh stops once the device is revoked, the tenant is disabled, or the member is set inactive.

Claude Code, Pi, Codex, OpenCode, Cline and Kilo Code can refresh a device token during a session, so all six run in device mode. Each does it through a mechanism its own docs describe, under [Supported integrations](#supported-integrations). Cline and Kilo Code always start the loopback relay, without `--relay`: Cline because its provider configuration takes a fixed key, Kilo Code so its inline config never holds a token that expires.

### Switch key

`prizmal` stores a Prizmal Switch API key in a single config file at `~/.prizmal/config.json`, created on first run and written with `0600` permissions (`0700` on the directory). On first launch it prompts for the key. Type a key and `prizmal` writes it to the file. Leave it empty and the next run prompts again. To run without the prompt, set the key with `--api-key` or `$PRIZMAL_SWITCH_KEY`, or write the file yourself.

The key is stored as **plain text by default**. This matches how the downstream coding harnesses store their own credentials, and a direct switch-key launch uses no local proxy or OS keyring. Passing `--relay`, or starting Cline or Kilo Code, adds a process-local loopback relay for that session. If you prefer not to keep a secret on disk, the `api_key` field is extensible to two other forms. It is one of:

**Plain string** (default)
```json
{"version": 1, "base_url": "https://api.prizmal.ai", "api_key": "sk-plain-text"}
```

**Environment variable**
```json
{"version": 1, "base_url": "https://api.prizmal.ai", "api_key": {"env": "PRIZMAL_API_KEY"}}
```

**Shell out** — run a command and use its trimmed stdout as the key (e.g. 1Password, `age`, `pass`)
```json
{"version": 1, "base_url": "https://api.prizmal.ai", "api_key": {"command": "op read op://Vault/item/field"}}
```

### Precedence

A launch prints the source of its key on stderr, and never the key. Under
`--relay`, the harness holds the relay's placeholder, and the line names the
credential the relay sends. The sources rank like this:

1. A device login. It replaces `$PRIZMAL_SWITCH_KEY` and the config file unless `--api-key` is given.
2. `--api-key`, for that launch only.
3. A key pasted at the Sign in picker after a deadline.
4. `$PRIZMAL_SWITCH_KEY`.
5. The selected profile's `api_key`, resolved per its form.
6. Nothing: a remote host is refused, and a loopback URL needs no key.

A named profile reads only its own credential: `--api-key` is refused, `$PRIZMAL_SWITCH_KEY` is not read, and `--url` or `$PRIZMAL_SWITCH_URL` must name the profile's own Switch. Its `api_key` env form reads that variable alone, and its device login reads the key under `~/.prizmal/profiles/NAME/`.

The URL resolves in a fixed order: `--url`, then `$PRIZMAL_SWITCH_URL`, then the selected profile's `base_url`, which for the default profile is the file's top level. An exported variable is the more specific choice, so it takes precedence over the file. A URL in any of the three must carry an `http://` or `https://` scheme and a host; `prizmal` refuses a malformed one and names the source and the value, because falling back to the default Switch would send your key to a host you did not name. When the flag or the variable supplies the key, `prizmal` doesn't resolve the file's `api_key`, and a `command` form doesn't run. The announcement looks like this:

```
using api key from: device login (~/.prizmal/device.key)
using api key from: --api-key
using api key from: $PRIZMAL_SWITCH_KEY
using api key from: config file (~/.prizmal/config.json)
```

A named profile's line names the profile, as in `profile "staging" in ~/.prizmal/config.json`. The announcement prints the source only, never the key's value, a prefix of it, its length, or a hash.

For the default profile, an enrolled device key takes precedence over both the config file and `$PRIZMAL_SWITCH_KEY` on the launches device login serves — `claude`, `pi`, `codex`, `opencode`, `cline`, `kilo`, `--list`, and a model pick — since it is the credential your tenant approved for this machine. `--api-key` and `--url` still win for one launch, so you can use a switch key on a device-signed machine.

`prizmal login` prints nothing on stdout. It signs in and exits. `prizmal auth token` is the internal helper the harnesses run for a device token: it prints one token on stdout and nothing else, and you don't run it by hand. It needs a device key, so it works on a machine that ran `prizmal login`. A CI machine holds no device key: give it a switch key in `$PRIZMAL_SWITCH_KEY` instead.

`--list` skips the announcement. Its output is the answer, and the line only gets in the way.

### Model discovery failures

Before a launch, `prizmal` asks the Switch for the tenant's models at `GET /v1/models`. When that request fails, `prizmal` prints one line on stderr with the endpoint, the key source, and the HTTP status:

```
warning: could not read models from https://api.prizmal.ai with api key from $PRIZMAL_SWITCH_KEY: model catalog request returned 401 Unauthorized
```

A launch that already has its model continues after the warning, without the extra picker rows and capabilities the list provides. `--list` and `--pick` stop with the same line as an error, because they can't answer without the list. A `401` means the key doesn't belong to this host: check the announced source first.

## Supported integrations

| Integration | Harness | Key wiring | Docs |
|---|---|---|---|
| `claude` | Claude Code | `ANTHROPIC_AUTH_TOKEN` (`ANTHROPIC_API_KEY` is emptied) | [docs/claude-code.md](docs/claude-code.md) |
| `codex` | OpenAI Codex CLI | `OPENAI_API_KEY` plus the `model_providers.prizmal` settings, passed as `-c` overrides so no file changes. In device mode, `model_providers.prizmal.auth` runs `prizmal auth token` instead, and no key is set | [docs/codex.md](docs/codex.md) |
| `opencode` | OpenCode | `provider.prizmal.options.apiKey` in the inline config; a device login instead loads a plugin that runs `prizmal auth token` before each request | [docs/opencode.md](docs/opencode.md) |
| `kilo` | Kilo Code | `provider.prizmal.options.apiKey` in the inline config `KILO_CONFIG_CONTENT`, which holds a per-launch placeholder; the launch always starts a loopback relay that holds the credential, so a device login refreshes per request; `--api responses` or `--api anthropic` picks another wire API | [docs/kilo.md](docs/kilo.md) |
| `cline` | Cline | `OPENAI_API_KEY`, which Cline reads when `providers.openai-compatible.settings` has no `apiKey`; the launch points its provider at a per-session loopback relay that holds the credential, so the `/model` picker lists your names and a device login refreshes per request. The launch also installs a local `prizmal_search` plugin that adds `prizmal_search__search`. Provider state goes under the data directory that `--data-dir` or `CLINE_DATA_DIR` sets | [docs/cline.md](docs/cline.md) |
| `pi` | Pi coding agent | `PRIZMAL_SWITCH_KEY`, which the provider in `PRIZMAL_PI_PROVIDER` refers to (pi 0.77.0 or later); a device login instead runs `prizmal auth token` for each request. A launch writes no configuration file and leaves `~/.pi/agent` untouched; `--persist` writes the provider into `models.json` | [docs/pi.md](docs/pi.md) |

Each doc covers how a launch configures that harness, what its device-login behavior is, how to undo the configuration with `--restore`, and how to run the harness against the Switch without the CLI.

A `codex` launch lists the same rows as the prizmal picker in Codex's `/model`, in the same order and with the Switch's labels and descriptions. Each entry offers the low, medium and high reasoning efforts and declares a 1,000,000-token `context_window`, the window every model the Switch serves has. A model whose `GET /v1/models` id ends in `[1m]` sits under the id without the suffix. `$HARNESS_CONTEXT_LENGTH` overrides the window. For the same list without `prizmal`, write a catalog with one entry per model from `GET /v1/models`, copy the complete example entry in [docs/codex.md](docs/codex.md#catalog-entry), and point `model_catalog_json` at the file. Codex rejects an entry that lacks any of the fields in that example.

A `codex` launch gives Codex its own system prompt. It reads the prompt of the installed Codex's default model with `codex debug models --bundled`, so the prompt always matches the installed version, and it stops with an error when Codex can't print it. To get the same prompt without `prizmal`, point `model_catalog_json` at a catalog whose entry for your model copies `base_instructions` and `model_messages` from that command's output.

## Commands

| Command | What it does |
|---|---|
| `prizmal [flags] INTEGRATION` | Launch an integration (the default command) |
| `prizmal login` | Sign in through your browser; re-run it to renew an expired sign-in or replace a revoked key |
| `prizmal login --profile NAME` | Sign a named profile in, creating it; a new profile needs `--url` |
| `prizmal login --reapprove` | Push the sign-in deadline back now; the printed link still needs a browser to confirm |
| `prizmal auth status` | Print the sign-in deadline and state without contacting the Switch; `--json` for a script |
| `prizmal auth token` | Print one device token on stdout (the Claude Code `apiKeyHelper`; internal) |
| `prizmal profile list` | Print the profiles in the config file, the active one starred |
| `prizmal profile use NAME` | Make NAME the profile a bare command runs |
| `prizmal profile remove NAME` | Delete a named profile's entry, leaving its device files in place |
| `prizmal doctor` | Report whether this machine can launch a harness against its Switch |

## Doctor

`prizmal doctor` reports whether this machine is set up to launch a harness against the Switch it is pointed at. It prints one line per check, sends one request, and writes nothing.

```
prizmal    0.4.1                          latest 0.4.1
config     /home/you/.prizmal/config.json  present
profile    default                        the default profile
switch     https://api.prizmal.ai         ok, 312 ms
credential device login, ~/.prizmal/device.key  expires in 5 days
tenant     12 models                      ok
default    frontier                       saved, listed
claude     no file                        a launch writes none
codex      ~/.codex/prizmal.config.toml   points at api.staging.example, warning
cline      ~/.cline/data                  points at this switch
kilo       no file                        a launch writes none
opencode   no file                        a launch writes none
pi         ~/.pi/agent/models.json        points at this switch
updates    checked 3 hours ago
1 warning, exit status 1
```

The lines are the CLI version and the release it was told about, the config file, the profile, the Switch and its round trip, the credential's source (never its value), the tenant's model count, the saved default, one line per harness whose file names a Switch, and the release-check cache. The three harnesses that get their endpoint on the command line write no file, and their line says so.

The command sends one `GET /v1/models`, bounded at five seconds, with the credential a launch would send, and never mints a token: a stale device cache is reported, not refreshed. It changes nothing, so the fix for a harness file that names another Switch is not a flag here: a Cline launch rewrites its provider entry, `prizmal --persist pi` rewrites `models.json`, and `prizmal --restore codex` removes the profile file an older build left.

`--json` prints one object with the same records. The exit status is 0 when every check passed or was not applicable, 1 on a warning, 2 on a failure, and 3 when the command could not run its checks: a profile the file does not hold, or a flag it does not know.

## Usage

```
prizmal [flags] [INTEGRATION] [-- EXTRA_ARGS...]

Flags:
      --allow-unauthenticated  allow an unauthenticated launch against a remote Switch
      --api string             wire API the harness speaks to the Switch: chat, responses or anthropic (default: the harness's own)
  -k, --api-key string         provider API key (or $PRIZMAL_SWITCH_KEY)
  -l, --list                   print the models this key's tenant serves, and exit
  -m, --model string           model to launch with; wins over the saved default
      --pick                   choose and save the default model for every harness
      --profile string         profile to run (or $PRIZMAL_PROFILE)
      --persist                write the config without launching (pi, cline)
      --relay                  hold the real key in a loopback relay during the launch
      --restore                undo prizmal's config and exit (pi, cline, codex)
      --subagent-model string  subagent model (Claude Code, Codex); names as --model
  -u, --url string             Switch URL (default https://api.prizmal.ai)
  -v, --version                print the version
  -y, --yes                    auto-approve confirmation prompts
```

Examples:

```bash
# Launch Claude Code against the Prizmal Switch
prizmal claude

# Choose a model from the menu, and save it as the default for every harness
# (a pick without --pick runs once; ctrl+s in the menu saves it)
prizmal --pick claude

# prizmal's own flags come before the integration name
prizmal --model gpt-oss:20b claude

# Keep the real credential in a loopback relay while any harness runs
prizmal --relay --model flash codex

# Claude Code, passing a harness flag straight through without a separator
prizmal claude --resume <session-id>

# Claude Code, with your own settings merged into the launch's
prizmal claude --settings ./my-claude-settings.json

# Codex, with the old `--` separator still accepted
prizmal codex -- --sandbox workspace-write

# Persist configuration only (no launch). Only harnesses that write a config take it
prizmal --persist cline

# Undo config changes made by a previous launch (pi, cline, codex; see the harness's doc)
prizmal --restore codex

# See which models your switch key can route to. The Switch resolves the list
# from the key alone, so it holds your tenant's models and no other tenant's.
# The tier aliases your tenant holds (frontier, core, flash, premier) lead,
# because they route too even though the Switch does not list them; the same
# aliases head the --pick menu.
prizmal --list
```

`--relay` starts a loopback HTTP relay for one launch. The harness receives a
random placeholder credential, and the relay replaces it with the launch's real
device token or switch key on every request. It works with Claude Code, Codex,
OpenCode, Pi, Cline and Kilo Code. The relay listens on an ephemeral loopback port, accepts
only that placeholder (Cline's model list request is the one exception), streams responses as they arrive, and refreshes and
replays once after a 401 when the credential source can refresh. It stops when
the harness exits. `--relay` is a launch flag: `--list`, `--restore` and
`--persist` refuse it, and the existing credential gate refuses a remote launch
that has no credential.

The picker shows every name `--list` prints, with one fold. A model whose `GET /v1/models` entry carries a tier sits under that tier's alias row, and the row names the folded model beside the tier's description. A model that holds several tiers gives a row for each.

Each harness labels the tier rows in its own words, and every row sends the tier's alias. Codex names each tier row after the model behind it and puts the word in the row's description, as in "Sol-like":

| Alias | Claude Code | Codex |
|---|---|---|
| `frontier` | Opus | Sol |
| `core` | Sonnet | Terra |
| `flash` | Haiku | Luna |
| `premier` | Fable | Astra |

pi, OpenCode and Cline show your models by name, with no tier rows. A tenant whose Switch reports no tier gets its models by name in every harness.

`prizmal` never writes your key to disk for any of the harnesses. It sets the key on the launched process's environment, and the config files it writes refer to that variable. Each harness's doc lists the variable. When the harness exits, the key goes with its process, and a plain launch also removes a key that an older `prizmal` wrote into one of those files.

Pass extra arguments for the harness after the integration name. prizmal's
own flags come before the name (see the Usage block above) and every
argument after it is handed to the harness unchanged, so `claude --resume
<session-id>` and any other harness flag need no separator. The `--`
separator is still accepted and consumed, and everything after it passes
through the same way. The exception is `--model`/`-m`, which a `claude` or `codex`
launch reads on either side of the integration name: prizmal owns the model
choice, so the two positions mean the same thing. The other exception is Claude
Code's `--settings`: a launch merges it into the settings it builds itself,
because Claude Code keeps only one and the launch's own settings are what make
the session work (see [the Claude Code doc](docs/claude-code.md)).

`--persist` and `--restore` act only where `prizmal` writes a config file: `pi`
and `cline`. A pi launch writes none, so `--persist pi` writes the provider into
`models.json`, and `--restore pi` takes it back. `--restore` also removes a
`codex` profile that an older `prizmal` wrote. Claude Code, OpenCode and Kilo
Code take their settings from the launch and write no file.

A launch always runs a real model. It takes the model from `--model`, from the
default an earlier `--pick` saved, or from the interactive picker when neither
supplies one. `--pick` saves one default, and every harness uses it when no
`--model` names another. A model chosen in the picker during a plain launch runs
that launch only. Press `ctrl+s` in the picker, or pass `--pick`, to save the choice
as the default. The first save creates `~/.prizmal/config.json` if the machine
has none, such as one that signed in with `prizmal login`, and the file holds
the default alone. The device key stays the credential. A saved default skips
the picker on a bare launch. When a launch has no model and no terminal to choose on, it stops,
and the error lists the names `--list` prints.

A launch that cannot ask stops. When stdin is not a terminal, or the harness
runs one prompt and exits (`claude -p`, `codex exec`, `opencode run`, `pi
--print`, or a Cline prompt), there is no session for a menu, so the launch
fails with an error that lists the names `--list` prints for your key. Pass one
of them with `--model`, or run `--pick` on a terminal.

`--model` takes a name your switch key routes, or the label `--list` and the
pickers print for it. A label drops the `claude-` prefix from the model's name, so
`tier-opus` and `claude-tier-opus` name the same model. Claude Code
launches also take its tier words (`sonnet`, `opus`, `haiku`, `fable`, `best`,
`opusplan`, in any case) for a tier your tenant holds, and Codex launches take
Sol, Terra, Luna and Astra, which the launch sends as the tier's alias. The
Switch routes the alias only, so a Codex word typed outside `prizmal` routes
nowhere.

`--subagent-model` takes the same names as `--model`, for the subagents of a
Claude Code or Codex session. A name that is not in the list only prints a
warning before the launch sends it.

`--list` prints each of your models once, under its own name. An alias that
routes to one of them, such as the legacy `claude-tier-opus`, is missing from
the list and still works with `--model`. The launch prints a warning for a
name missing from the list, then sends the name you pass. The Switch returns
its own error for a name it does not route. `--list` is also the cheapest
credential check: a refused key stops with the endpoint, the key source and the
status, and a `401` means the key belongs to another host.

Backups of any modified config files are kept in `~/.prizmal/backup/`.
Each launch, `--persist` and `--restore` deletes any backup there that
has a Switch key in it, and prints the path of each file it deletes. A
backup counts as key-bearing when one object in it has an `apiKey` or
`api_key` next to a `baseUrl` or `base_url` on a `prizmal.ai` host or on
the configured `--url` host. That rule matches a rotated key, and a key
from another tenant, as well as the current one. A key for any other
endpoint is yours, and the backup that has it stays.

## Building

Requires Go 1.26+.

```bash
go build ./cmd/prizmal
go test ./...
```

`prizmal --version` reports where the binary came from: the git tag on a release build (stamped by goreleaser), the pseudo-version of a `go install …@version` build, or the short commit id of a build from a git checkout. It then asks the Switch which release your account may be offered, and says on stderr when that release is newer, so asking for the version also answers whether the binary is current.

## License

MIT licensed — see [LICENSE](LICENSE). Copyright (c) Ollama; Copyright (c) Prizmal Inc.
