# `prizmal doctor`

One command answers whether this machine is set up to launch a harness against the Switch it is pointed at. It prints one line per check, sends one request, and exits non-zero when a check fails, so a script can gate on it.

The command exists for one failure mode: a harness configuration that named a Switch still names it after the credential moved, and nothing says so until the harness fails mid-session with a 401 nobody can explain. A launch reads the config file and its own settings at start, so a launch is never stale. What goes stale is everything a launch wrote to a harness's own files, and everything a helper reads without the launch's environment.

The rendering, with invented values:

```
prizmal     0.4.1                          no release answer recorded
config      /home/you/.prizmal/config.json  present
profile     default                        the file's active profile
switch      https://api.prizmal.ai         ok, 312 ms
credential  device login                   expires in 5 days
tenant      12 models                      ok
default     frontier                       saved, listed
claude      no file                        a launch writes none
codex       ~/.codex/prizmal.config.toml   points at api.staging.example, warning
cline       ~/.cline/data                  points at this switch
kilo        no file                        a launch writes none
opencode    no file                        a launch writes none
pi          ~/.pi/agent/models.json        points at this switch
updates     checked 3 hours ago
1 warning, exit status 1
```

## The checks

| Line | What it asserts | Where the answer already exists |
| --- | --- | --- |
| `prizmal` | this build, and the newest release this build was told about | `versionDisplay` (`cmd/prizmal/version.go`), `update.Current`, the cached `Checked` and `Latest` in `update-check.json` |
| `config` | the config file is present and parses | `config.Path`, `config.Load`, `config.ErrNoConfig` |
| `profile` | which profile the command reports on | `config.SelectProfile`, `config.ProfileNames`, `cmd/prizmal/profiles.go` |
| `switch` | the resolved Switch URL answered, or the selection refused for naming none or another one | `envconfig.BaseURL`, `envconfig.ConnectableHost`, `checkBaseURLSources`, `sealProfile` |
| `credential` | the source the profile's credential resolves from, never the value | `envconfig.APIKeySource`, `configKeySource`, `announceProfileSeal`, `device.LoadCachedToken`, `device.ReauthWarning` |
| `tenant` | the tenant behind that credential serves models | `launcher.ListSwitchModels` |
| `default` | the saved `default_model` is one the tenant lists | `config.Settings(name).DefaultModel`, `launcher.Lists` |
| `claude`, `codex`, `cline`, `kilo`, `opencode`, `pi` | the file that harness reads names this Switch, or the launch writes none | each launcher's writer, listed below |
| `updates` | when the release check last ran | the `Checked` stamp in `update-check.json`, `update.Disabled` |

Every line is a printer over a fact the CLI already holds or already computes at launch. The command resolves nothing a second time. The two things it needs and does not have are a read of `update-check.json` and a comparison of a harness's stored endpoint with this Switch; both are small exported readers over the writer that owns the file, named in "What the implementation touches".

## The profile the report is about

A machine can keep several profiles, each naming one Switch with one credential ([the profiles design](profiles.md)). The command selects a profile exactly as a launch does, `--profile`, then `$PRIZMAL_PROFILE`, then `active_profile`, then `default`, through `config.SelectProfile`, and says on the `profile` line which one it reported on and why. Every line below it describes that profile and no other. A report that mixed two profiles would describe a Switch the operator is not using, which is the failure the command exists to prevent.

A profile whose name the file does not hold stops the command with exit 3 and the names the file does hold, which is what `config.SelectProfile` already answers.

`profile remove NAME` refuses the default profile and the active one, and leaves a removed profile's device files where they are, naming the directory. A directory left behind is therefore not a profile: the command reports the profiles the file holds and nothing else.

### The credential line

The line prints the source name a launch announces, so the doctor and a launch say the same thing about the same profile. Those names are `envconfig.KeySource` and one more beside it:

| Source a launch announces | Where it comes from |
| --- | --- |
| `--api-key` | `envconfig.KeySourceFlag`, the default profile |
| `$PRIZMAL_SWITCH_KEY` | `envconfig.KeySourceEnv`, the default profile |
| `config file (~/.prizmal/config.json)` | `envconfig.KeySourceConfig`, the default profile's key |
| `device login (~/.prizmal/device.key)` | `envconfig.KeySourceDevice` |
| `profile "staging" in config.json` | `configKeySource`, the named profile's own `api_key` |

`KeySourceDevice` spells the default profile's file, and a named profile's key is not there, so the line prints `device login` and then the file it read, `filepath.Join(device.Dir(), device.KeyFileName)`, which is the fact the operator needs. That is the one place the line does not echo the launch's own string, and it is why the design reads `device.Dir()` rather than the path a login message prints.

A named profile is sealed ([the profiles design](profiles.md), merged): it reads its own credential and nothing else. `--api-key` is refused for it, `$PRIZMAL_SWITCH_KEY` is not read at all, and `api_key: {"env": "X"}` means that variable and no other. The line therefore reports the profile's own credential, and when the operator has exported the ambient switch key anyway it says so on the same line, in the words `announceProfileSeal` uses: `profile "staging" does not read $PRIZMAL_SWITCH_KEY; it sends the credential its entry holds`.

The day count is the only thing the line adds, and only a device login has one: it comes from that profile's `CachedToken.ReauthBy` through `device.ReauthWarning`, which already floors a duration to whole days or hours.

| The profile | `credential` reads | State |
| --- | --- | --- |
| default, device login, deadline far | `device login, ~/.prizmal/device.key`, `expires in 5 days` | ok |
| default, device login, deadline under a day | the same, at the hours it has left | warn |
| default, device login, deadline passed, a switch key in the chain | the same, `expired; a launch uses the switch key from $PRIZMAL_SWITCH_KEY` | warn |
| default, device login, deadline passed, nothing else | the same, `expired; a launch stops` | fail |
| default, a key from the flag, the variable or the file | that source, verbatim | ok |
| named, an `api_key` in any of its three forms | `profile "staging" in config.json` | ok |
| named, an `api_key` whose env or command form fails | the same, with the variable or the command that failed | fail |
| named, `device_login`, deadline far | `device login, ~/.prizmal/profiles/staging/device.key`, `expires in 5 days` | ok |
| named, `device_login`, deadline under a day | the same, at the hours it has left | warn |
| named, `device_login`, deadline passed | the same, `expired; a sealed profile has no key to fall back to` | fail |
| named, `device_login`, no device key yet | `device login`, `no key at ~/.prizmal/profiles/staging; run prizmal login --profile staging` | fail |
| named, `--api-key` passed | `--api-key`, `refused: profile "staging" reads only its own credential` | fail |
| named, no credential at all | `no stored credential` | fail |

`no stored credential` is `profileCredential`'s phrase for the same fact, so `prizmal profile list` and the doctor name a profile without a key the same way.

A login serves a device profile with its own key: `login --profile staging` creates the profile when it is new, which needs `--url` or `$PRIZMAL_SWITCH_URL`, re-enrols it when it exists, and refuses a profile that holds a switch key, because a profile holds one credential kind. The credential line's fix text follows those rules: a missing device key names a login with `--profile`, and a profile that holds a switch key never needs one.

Only the default profile falls back to a switch key, which is why a passed deadline is a warning there and a failure for a sealed profile: a named profile has no second credential to fall back to. The failing rows are the failures the command exists to surface. None of them prints a key, a prefix, a length or a hash: the line carries a source name, a profile name and, for a device login, a number of days.

### The switch line

A named profile must name its Switch, and the choice is checked against it before anything dials. Four states, each of which the line reports as a failure with what it saw and what it expected, and none of them as a latency:

| What the selection names | `switch` reads |
| --- | --- |
| no `base_url` in the profile's entry | `profile "staging" names no Switch`, expected a Switch URL |
| a `base_url` this CLI cannot dial | the value, the source `profile "staging"`, and why it cannot be dialled |
| a `--url` naming another Switch | both URLs, from `sealProfile`: `profile "staging" belongs to https://api.staging.example, and --url names https://api.prizmal.ai` |
| a `$PRIZMAL_SWITCH_URL` naming another Switch | the same sentence, naming the variable |

The `--url` and `$PRIZMAL_SWITCH_URL` refusals are `sealProfile`'s, and they quote both URLs so the operator can see which of the two is wrong. Every URL the line prints has any `user:password` taken out first: a base URL is only checked for scheme, host, port, query and fragment, so a URL with a password in it is one the CLI accepts, and printing it as typed would put that password on the terminal and in the `--json` object. The doctor takes `--url` and `--api-key` exactly as a launch does, so those refusals reach its report rather than changing what it measures.

The default profile needs no `base_url`: `--url`, `$PRIZMAL_SWITCH_URL`, its own `base_url` and the default host follow in that order, so the line prints the URL that resolution produced.

What this design assumes: the profiles code as merged, where `device.Dir()` resolves a named profile's key and token cache under `~/.prizmal/profiles/<name>/` and the default profile keeps `~/.prizmal/device.key`. The days-left figure comes from that profile's `token.json` and never from the default profile's cache. The credential line reads the profile's own directory, and not the path a login message prints: `Generated a new device key at ~/.prizmal/device.key` still names the default profile's file for a named profile, and the correction is [#179](https://github.com/PrizmalAi/prizmal-cli/issues/179).

## The request

The command sends one request: `GET <switch>/v1/models` with the credential a launch would send, through `launcher.ListSwitchModels`, the reader behind `prizmal --list`. That reader builds the URL from `envconfig.ConnectableHost` through the same `switchCatalogURL` a launch's catalog fetch uses, and it is bounded by `switchCatalogTimeout`. One request answers three lines: the Switch is reachable (and how long it took), the credential the profile holds is accepted, and the tenant serves this many models. No other line dials anything.

| The answer | `switch` | `tenant` |
| --- | --- | --- |
| 200 with models | ok, with the round trip in milliseconds | ok, with the count |
| 200 with none | ok | warn: the tenant serves no models, so a picker has nothing to offer |
| 401 | ok: the Switch answered | fail when the command sent a credential; not checked when it sent none |
| 404 | ok | warn: this Switch has no model list, so a listing cannot be read, while a launch still works |
| the selection names no Switch, or another Switch than its own | fail, with what it saw and expected | not checked, no request sent |
| 5xx | fail, with the status | not checked |
| connection refused, DNS failure | fail, with the reason | not checked |
| no answer within 5 seconds | fail: no answer within 5 s | not checked |

The 5-second bound is the catalog fetch's own (`switchCatalogTimeout`). Local lines are computed and printed while the request is in flight, so a Switch that never answers costs the report one line, not the whole command. The exit status is computed once every line has a verdict.

The `default` line compares the saved `default_model` with that list through `launcher.Lists`. A tier alias counts as listed when the list holds the config the alias names, which is the rule `--list` prints by, and a name the list does not carry reads a warning rather than a failure: a launch sends a typed or saved name as it is, because the Switch also routes aliases it does not list.

The credential the request carries is the one a launch would send, in every case the command can reach without writing.

- A switch key from the flag, the variable or the entry is sent as it resolves.
- A device login with a cached token that is still fresh sends that token.
- A device login whose deadline has passed, with a switch key in the chain, sends that switch key, because a launch falls back to it and minting is not needed to prove it works.
- A device login whose deadline has passed with nothing to fall back to, or whose cache is stale while the deadline stands, sends no credential: the first would stop a launch, and the second needs a refresh, which writes the cache.

A 401 from a request that carried no credential is not a failure of the operator's setup, so it marks `tenant` as not checked and says why: the cached token is stale, and the next launch refreshes it. The `credential` line still reports the deadline, which the cache records.

## The two cached lines

The `prizmal` and `updates` lines read `update-check.json`, the cache the launch's check already writes beside the config file. Nothing is fetched: the check asks GitHub or the Switch, it writes the cache, and running it is a second request and a write, both of which this command refuses.

- `Checked` and `Latest` are the two facts. `Latest` newer than this build reads `warn`, and the line names the version. Equal or older reads `ok`. Empty reads `no release answer recorded`, which is what the launch left after a query that got no answer, and is not a warning: the answer that matters is that the check has not produced one.
- `Current` in the cache names the build that wrote it. A record for another version is `not checked since this version was installed`, because the launch's own cache is written for the running build.
- `check_updates: false` in the config file, or `$PRIZMAL_NO_UPDATE_CHECK`, reads `off`: the check is the operator's choice, and a command that reported it as a failure would nag about a setting.
- A build with no version, such as a local `go build`, reads `not checked` and never warns.

## The harness lines

Each line is about the file that harness reads, and only the files a prizmal command writes. "Points at this switch" means the endpoint stored in the file is this profile's Switch, compared as `scheme://host:port` with the path it was written with, so a `/v1` difference between two writers is not a mismatch.

| Harness | File | Written by | What the line compares |
| --- | --- | --- | --- |
| `claude` | none | nothing: `prizmal claude` passes the endpoint in `ANTHROPIC_BASE_URL` and the settings JSON | nothing. The line reads `no file, a launch writes none` |
| `codex` | `~/.codex/prizmal.config.toml` | an older prizmal build, and the manual setup in [the Codex doc](../codex.md) | `model_providers.prizmal.base_url` against `envconfig.OpenAIBaseURL(true)` |
| `cline` | `<data dir>/settings/providers.json` and `<data dir>/globalState.json` | every launch, through `Edit` | the provider entry's `settings.baseUrl`, and the mode host fields, against this Switch |
| `kilo` | none | nothing: the whole config rides in `KILO_CONFIG_CONTENT` | nothing. Every launch rewrites it, so it cannot be stale |
| `opencode` | none | nothing: the whole config rides in `OPENCODE_CONFIG_CONTENT` | nothing |
| `pi` | `~/.pi/agent/models.json` | `prizmal --persist pi`, and any launch older than the change that stopped a launch writing the user's config | `providers.prizmal.baseUrl` against `envconfig.OpenAIBaseURL(false)` |

Three harnesses get their endpoint on the command line or the child environment and write no file that names a Switch. For them the line says so, and says it is not applicable rather than ok: an ok would claim a check the command cannot make. This is the rule the model enforces, and it is why `claude`, `kilo` and `opencode` never carry a mismatch.

For the three that do write a file, the line has five states:

| What the file holds | The line | State |
| --- | --- | --- |
| no file, or no entry for this integration | `no file` | not applicable: a launch writes what it needs, so there is nothing to drift |
| this Switch | `points at this switch` | ok |
| another Switch | `points at api.staging.example, warning` | warn, naming the endpoint it found and the one expected |
| a loopback relay address | `points at 127.0.0.1, from a launch that did not finish` | warn: a relay that was killed left its address behind |
| a file that does not parse | `unreadable, warning` | warn, with the parse error |

An entry that is not prizmal's own is not applicable, not a mismatch. In Cline's `providers.json`, the `openai-compatible` entry is shared with every other OpenAI-compatible endpoint an operator configures, so the line needs evidence that prizmal wrote it. Four kinds count: the entry's `baseUrl` is this Switch; it is any `prizmal.ai` host, which covers the other deployments of this product, including the staging one a mismatch most often names; it is a loopback address, which is a relay that did not clean up; or `fileutil.BackupDir()` holds prizmal's own pre-launch copy of that file. A provider entry on somebody else's endpoint with none of those is the operator's own setting, and the command has nothing to say about it.

The loopback case is why host matching alone is not the rule: a killed launch leaves `http://127.0.0.1:<port>/v1` in Cline's file, and a filter that read only `prizmal.ai` hosts and this Switch would suppress exactly the warning the line exists for.

Pi's line reads the file the persist path writes. A launch after #158 removes the prizmal provider from the copy it hands Pi and leaves the user's file alone, so a provider entry there is what `--persist` wrote or what an older launch left, and either way a bare `pi` reads it. A stale entry there is the sharpest case in the table: it is the one place where a bare run of the harness, with no prizmal in the process, uses an endpoint no launch will correct.

## Exit status and format

| Exit | Meaning |
| --- | --- |
| 0 | every check passed, or was not applicable |
| 1 | at least one warning and no failure |
| 2 | at least one failure |
| 3 | the command could not run its checks: the profile it was told to report on is not in the file, or it was given a flag it does not have |

The three numbers follow the convention a monitoring plugin already uses, so a script that knows `check_*` reads this command without learning anything new. The sample rendering above exits 1: one warning and no failure.

A profile name the file does not hold is 3, not 2, because no check ran: the operator typed a name, and the fix is to type another one. A config file that does not parse is 2, because the checks ran and the file failed its own.

A profile name the file does not hold also prints the profile line with the names the file does hold, which is what `profile use` does with a typo.

### `--json`

The command takes `--json`, which prints one object and no colours:

```json
{
  "profile": "default",
  "checks": [
    {"name": "switch", "status": "ok", "detail": "312 ms", "subject": "https://api.prizmal.ai"},
    {"name": "codex", "status": "warn", "subject": "/home/you/.codex/prizmal.config.toml",
     "saw": "https://api.staging.example/v1/", "expected": "https://api.prizmal.ai/v1/"}
  ],
  "warnings": 1, "failures": 0, "exit": 1
}
```

It exists because the exit status answers "is this machine ready" and not "which line". A script that has to name the failing check would otherwise parse aligned columns, which is a format the command is then not free to change. Both renderings print the same record, so the rule that no line carries a secret holds for the object too: a field is a status, a subject, a source name, a count or a duration, never a credential.

The text rendering is the one a person reads, and it is what the terminal baselines capture.

## What the command must not do

- **No writes.** Not the config file, not the token cache, not `update-check.json`, not a harness file. The update check is read from its cache and never run, because running it writes the cache and asks the Switch a second question.
- **No repair.** Nothing is rewritten and no file is deleted. The line names the endpoint it found and the one it expected; the fix is the operator's, and for a harness file it is a launch (or `--persist`, where the harness has one), never a flag on this command.
- **No `--fix`.** A repair needs its own decision, its own backups and its own rollback, and this design does not take it.
- **No prompt.** The command never asks a question, never opens a browser and never installs a harness.
- **No first-run sign-in.** A machine with no config file gets a report, not a browser.

## What happens on a bare machine

A machine with no `~/.prizmal/config.json` has the default profile and nothing else. The `config` line reads `no file`, and the checks that need a profile still run: a device login lives in `~/.prizmal/device.key` and needs no config file, and `$PRIZMAL_SWITCH_URL` and `$PRIZMAL_SWITCH_KEY` are read as they are today.

- With a device key, the report is a normal one at the default host.
- With nothing at all, `credential` reads `no credential` and fails, because a launch at a remote host is refused. That is the first-run case, and the line names `prizmal login` as the fix.
- Against a loopback Switch, no credential is needed, and the line reads `no credential, this Switch needs none`.

## What the implementation touches

The command is a printer over facts the CLI holds. Each reader below is the one that already answers the question at launch, or a small exported reader beside the writer that owns the file.

| Where | What | Why there |
| --- | --- | --- |
| `cmd/prizmal/doctor.go` | the command, the line record, the text and `--json` renderers, the exit status | one new file, no change to the launch path |
| `cmd/prizmal/main.go` | one `AddCommand` call | the subcommand sits beside `login` and `auth` |
| `internal/update` | a read-only view of the cached check: `Checked`, `Latest`, `Current` |
| `internal/device` | a key and token-cache read that takes a directory, so a named profile's files under `profiles/<name>/` are read with the same code as the default profile's | `stateStore` already reads the file; the launch's check is not run here |
| `internal/launcher/codex`, `internal/launcher/cline`, `internal/launcher/pi` | an endpoint reader beside each writer, reusing that writer's path and field names | the path and the field are the writer's knowledge, not the command's |
| `internal/launcher` | which integrations write a config, from the existing `EditsOnLaunch` seam, and the six runners by name | the command must not hold its own list of harnesses |
| `internal/fileutil` | the switch-endpoint test the Cline line needs, exported | it already decides whether a retained backup holds a Switch key, for the same reason |
| `cmd/prizmal/testdata/terminal/prizmal` | the help baseline, which gains the command, and a capture per doctor screen | a new screen on the operator's terminal is a baseline |
| `README.md` | the `prizmal doctor` usage section | the README's Usage block is checked against the binary's flags |

Nothing else changes. The command adds no dependency, writes no file, and leaves the launch path untouched: the only shared code it calls is code a launch already calls.

## Assumptions

1. The command reports on one profile. A machine that keeps several profiles needs the `profile` line first, and reporting on more than one would make every other line ambiguous.
2. The tenant is reported by its model count. The CLI holds no tenant name: `GET /v1/models` answers models and the Switch resolves the tenant from the bearer key alone, so a tenant line that printed a name would print a name nothing in the CLI can read. The count is the same list `prizmal --list` prints.
3. The credential for the request is the cached device token or a switch key, never a freshly minted token. A mint is a write, and a stale cache is reported by the `credential` line rather than repaired here.
4. The request is `GET /v1/models`. It is the only route that proves reachability, credential acceptance and the tenant in one call, and it is the route a launch's model decision already depends on.
5. `--json` is part of the command from its first release, because the exit status alone cannot name a failing check.
6. Harness files are compared by endpoint, not by model. A model name a harness file holds can be stale for reasons this command cannot separate, and the drift the command exists for is the endpoint.
7. A named profile is sealed, as the merged design has it: its own credential, no `--api-key`, and no `$PRIZMAL_SWITCH_KEY`.
8. The per-profile device directory is #178. The design assumes it merged and says on one line what the report reads until then.

## What the model checked

[`doctor/Doctor.tla`](doctor/Doctor.tla) models the machine the command starts on, every line it can print, the one request, and the exit status. The invariants are that the command sends at most one request, writes nothing, prints no secret, sends the credential a launch would send, names the source a launch of that profile reads, settles its local lines whatever the Switch does, never claims a harness whose launch writes no file points anywhere, states what it saw and expected on every warning and failure, derives the exit status from the line states, and does not blame a device login for a 401 it caused by sending nothing. The property is that every run ends, a Switch that never answers included. Each holds at the bounds in [the model's README](doctor/README.md), and each rejected implementation listed there breaks the invariant that rejects it.
