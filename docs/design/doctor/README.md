# The `doctor` model

[`Doctor.tla`](Doctor.tla) models `prizmal doctor` as the design in [`../doctor.md`](../doctor.md) states it: the machine the command starts on, every line it can print, the one request it sends, and the exit status it ends with.

The command reads one machine: the config file and the profile it selects, the credential that profile holds, the device token cache, the update cache, each harness's files, how the Switch will answer, and whether the Switch URL the command resolved carries a user:password. Those are the inputs, named `cfg`, `prof`, `key`, `devKey`, `cache`, `deadline`, `answer`, `dflt`, `hfile`, `upd` and `urlUser`. A run then settles its local lines, sends at most one request, settles the lines that need the answer, and exits.

Each line is a record: its state (`ok`, `warn`, `fail` or `na`), whether it states what it saw and what it expected, and the set of atoms it prints. The text rendering and `--json` print the same record, so the rule about secrets holds for both. The atoms a line may never carry are `key`, `token`, `seed` and `userinfo`, the four things a credential or a URL with a password in it would put in front of a person.

The `answer` values are what the Switch does with `GET /v1/models`: `ok` and `okempty` with and without models, `unauth` for 401, `notfound` for 404, `error` for a 5xx, `refused` for no connection, `hang` for a Switch that never answers, and `badurl` for a Switch URL the CLI refuses before it dials. `noswitch` is the selection refused for naming none, a named profile whose entry holds no `base_url`, and `otherurl` a URL that names another Switch than the profile's. Both stop the command before any request.

The credential a profile holds is a key kind: the default profile's no key against a loopback or a remote Switch, the flag, the variable, the file, an unreadable env or command form, or a device login. A sealed named profile's own entry in its three forms, the `--api-key` it refuses, an unreadable form, or its own device login.

Each mutation constant, set `TRUE`, is an implementation the design rejects. A configuration that sets one shows which invariant the rejection protects.

## How to run it

```sh
./run-all.sh
```

It needs `everystate` and `jq` on `PATH`.

Each line is one configuration: its exit code, the invariant, the distinct states and the actions of the shortest trace, after the initial state. A configuration's exit 0 means the invariant holds at that bound; 12 means a reachable state breaks it; 13 means the property fails, and the trace names the actions that lead to the loop. `Doctor.cfg` runs the design as written over the full product and checks no invariant of its own.

The script always exits 0 and says so on its last line, because thirteen of its configurations are expected to fail: a shell status that folded them together would call a working suite broken.

The `everystate` on `PATH` is the fleet's memory guard, which stops a run at 4G or at `EVERYSTATE_MEMORY`. The whole suite finishes in about twenty-seven seconds. `Doctor.cfg` is the largest run at 2,972,200 distinct states; every other run is between a handful of states and about sixty-four thousand.

## The design's verdicts

Every run below sets the mutation constants to `FALSE`, that is, the design as written.

| Invariant | What it says | Verdict |
| --- | --- | --- |
| `OneRequest` | The command asks the Switch at most once, a device login whose cached token is not fresh included | **Holds**, 6,148 states |
| `NoWrite` | The command writes no config, no token cache, no update cache and no harness file | **Holds**, 210 states |
| `NoSecretInLine` | No line prints a switch key, a device token, a device key or a password a URL carries | **Holds**, 4,704 states |
| `RequestSendsLaunchCredential` | The request carries the credential a launch would send, including the fallback key of a device login past its deadline; it goes without one only when a launch would have to mint a token | **Holds**, 756 states |
| `CredentialNamesLaunchSource` | The credential line names the source a launch of this profile reads, and never the value | **Holds**, 560 states |
| `LocalLinesIgnoreSwitch` | Every local line says what the files and the environment say, whether the request is pending, answered or timed out | **Holds**, 63,888 states |
| `HonestHarnessLine` | A harness whose launch writes no config is never reported as pointing anywhere; a line reads ok only for a file that names this Switch; a file that names another Switch or a relay never reads ok | **Holds**, 14 states over all six harnesses with one file state, and 98 over one harness and the seven file states |
| `FailSaysSawAndExpected` | Every warning and every failure states what it saw and what it expected | **Holds**, 840 states |
| `ExitFollowsChecks` | The exit status is a function of the line states, and a profile name the file does not hold is 3 whatever the lines say | **Holds**, 504 states |
| `NoMintNoBlame` | A device login whose cached token is not fresh is never blamed for the 401 the command caused by sending nothing | **Holds**, 532 states |
| `Finishes` | Every run ends, a Switch that never answers included | **Holds**, 1,152 states |

## The rejected implementations, and what each breaks

Each row is a design choice the model rejects, stated as a constant. Setting it shows the invariant that choice would break, with the trace that shows how.

| Rejected implementation | Constant | Breaks | Trace | States |
| --- | --- | --- | --- | --- |
| A stale device token is refreshed before the request, so the report is fresh | `RefreshOnStale` | `OneRequest` | `Send` | 22 |
| The command runs the launch's update check, so its line is current | `RunUpdateCheck` | `NoWrite` | `LocalLines` | 4 |
| A harness file that names another Switch is corrected | `RepairDrift` | `NoWrite` | `LocalLines` | 6 |
| The credential line shows the first characters of the key, to tell two keys apart | `PrintKeyPrefix` | `NoSecretInLine` | `LocalLines` | 7 |
| A URL is printed as stored, userinfo included | `RawURL` | `NoSecretInLine` | `LocalLines` | 2 |
| A device login with no fresh token sends the switch key the default chain holds | `SwitchKeyForDevice` | `RequestSendsLaunchCredential` | `Send` | 6 |
| The credential line names the `--api-key` a sealed profile refuses | `UnsealedReport` | `CredentialNamesLaunchSource` | `LocalLines` | 6 |
| The local lines wait for the answer, and a failed request blanks them | `LocalWaitsForSwitch` | `LocalLinesIgnoreSwitch` | `Send, Timeout, LocalLines` | 15 |
| A harness that writes no config reads "points at this switch" | `ReportUnwritten` | `HonestHarnessLine` | `LocalLines` | 2 |
| A failed line says it failed and not what it expected | `BareFailure` | `FailSaysSawAndExpected` | `LocalLines` | 2 |
| A warning leaves the exit status at 0 | `WarnExitsZero` | `ExitFollowsChecks` | `LocalLines, Send, Answer, RemoteLines, Finish` | 13 |
| A 401 is blamed on the credential when the request carried none | `BlameStaleCache` | `NoMintNoBlame` | `Send, Answer, RemoteLines` | 15 |
| The request has no deadline | `NoTimeout` | `Finishes` | `LocalLines, Send`, then no step is possible | 4 |

`NoTimeout` fails the property rather than an invariant, and its trace ends in the state where the request is in flight and nothing can move it.

`WarnExitsZero` needs a warning to be reachable, which a file naming another Switch supplies; the run's own `ExitOf` then answers 0 while the line says warn.

## What the model leaves out

- **The command line.** `--json`, `--profile` and a flag the binary does not know are parsed before any check runs. The model takes the selected profile as given and covers one command-line outcome, a name the file does not hold, as exit 3. A parser that reads the wrong flag, or an unknown flag, is outside it; the CLI's own dispatch already exits 3 there.
- **The timeout's value.** `NoTimeout` says whether a deadline exists, and the design's 5 seconds is the catalog fetch's existing constant. How long a hang lasts is not a state the model distinguishes.
- **What the credential reader costs.** Resolving an `api_key` command form runs a shell command. The model records only which source the launch reads, not how long the read takes.
- **The harness file formats.** A file is `this`, `other`, `loopback`, `foreign` or unreadable. How many formats a reader must parse, and which field holds the endpoint, is named in the design and is not a state.
- **The rendering.** The model says which atoms a line prints, not the column widths or the colours. The terminal baselines pin those.
- **The redaction.** Every URL a line prints has any user:password removed, and the model states that as an atom no line may carry: the switch line prints its URL through `UrlAtom`, and only the `RawURL` constant lets the userinfo through.

## Bounds

Every run is exhaustive over its configuration: one harness, or all six where the invariant is about which harness may be reported, and every input the constraints in `Init` allow. `Doctor.cfg` names the whole product: three config-file states, three profile states, ten credential kinds, a device key present or not, three token-cache states, four deadline states, ten Switch answers, three saved-default states, seven harness-file states, five update-cache states and a URL with or without user:password. That product is 4,536,000 combinations on paper, and the constraints in `Init` leave 313,250 of them. The constraints are: a named profile exists only in a readable file and holds one of its own credential kinds; only a device login gives a profile a device key; a token cache and a deadline exist only beside that key; a saved default exists only in a readable file; the two refused selections, a profile that names no Switch and a URL that names another one, belong to a named profile; and a model list with nothing in it cannot carry the saved default. The last two depend on the Switch answer, which is why the count is enumerated rather than a product a reader multiplies. The run then reaches 2,972,200 distinct states, because the command's own steps add states the initial product does not enumerate. The largest bounded run is `Doctor.cfg`; the whole suite takes about twenty-seven seconds. A bound of one harness and one file per harness is what fits in memory, not what the design is limited to: every action is written over the set of harness names, so the same spec covers the six the CLI ships.

When a run needs a smaller bound, its configuration names the domains it needs and nothing else. The one place a run must be split is `HonestHarnessLine`: all six harnesses with one file state, which is the rule about a harness whose launch writes no config, and one written harness with all seven file states, which is the rule about what a stored endpoint may read. Six harnesses times seven file states is 117,649 initial states on its own, and the split keeps each half small.
