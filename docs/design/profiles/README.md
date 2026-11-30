# The profile model

`Profiles.tla` checks the design in [../profiles.md](../profiles.md) with [everystate](https://github.com/elecnix/everystate), a TLA+ model checker that keeps every state it has seen. The design is implemented: `config.Update` is the file's only writer, the schema and the selection live in `internal/config`, and each profile's device key and token cache sit under `profiles/<name>/`. A change that alters a rule re-runs the configurations that cover that rule.

## What the model has

The file is four maps over the profile names (`kind`, `stored`, `model`, `active`), plus the operator's shell (`PRIZMAL_PROFILE`, `PRIZMAL_SWITCH_KEY`, and whether each env-only profile's variable is set). A process starts, selects one profile, resolves one credential, and either launches a harness or performs one write. A launched session then runs its credential helper. The ghosts (`file0`, `expected`, `intended`, `lastLogin`) are the model's memory of what the file was and what each command was asked to change; the invariants read them.

A profile's kind is `absent`, `none`, `key` (a stored switch key), `device` (a device login), `both` (a key and a device login, which only the default profile may hold), or `envonly` (a key from one environment variable). A credential is tagged with where it came from: the profile's own name, `--api-key`, or `$PRIZMAL_SWITCH_KEY`. That tag is what makes a crossing visible.

## How to run it

```sh
./run-all.sh
```

It needs `everystate` and `jq` on `PATH`.

Each line is one configuration: its exit code, the invariant, the distinct states and the actions of the shortest trace. Exit 0 means the invariant holds at that bound; exit 12 means a reachable state breaks it, and the trace names the actions that lead there. `Profiles.cfg` runs every invariant together.

The `everystate` on `PATH` is the fleet's memory guard, which stops a run at 4G or at `EVERYSTATE_MEMORY`. Every run here finishes in about a second and none comes near the ceiling.

## The design's verdicts

Every run below sets the mutation constants to `FALSE`, that is, the design as written. The one-process configurations start from any file the model allows; the two-process ones start from one empty old file, so that the state space stays inside the ceiling while still interleaving two writers.

| Invariant | What it says | Verdict |
| --- | --- | --- |
| `EnvOnlyFromVar` | A launch of an env-only profile sends the key from its own variable, and nothing when the variable is unset | **Holds**, 153,360 states |
| `ExactlyOneActive` | `active_profile` names a profile that exists, and a session's helper resolves the profile its launch resolved | **Holds**, 153,360 states |
| `OldFileRoundTrips` | A file with no `profiles` and no `active_profile` keeps every member no command asked to change | **Holds**, 153,360 states |
| `UnaskedMembersKept` | No save deletes or rewrites a member the command was not asked to change | **Holds**, 153,360 states |
| `LoginWritesOnlySelected` | A login changes only its own profile's kind and credential | **Holds**, 153,360 states |
| `NoCredentialCrossing` | No profile keeps another profile's credential, and no launch or helper sends one | **Holds**, 153,360 states |
| `NoLostWrite` | The file is what applying every committed write, one at a time, leads to | **Holds**, 21,336 states with two processes; **holds** with two named profiles at 118,656 |

## The rejected implementations, and what each breaks

Each row is a design choice the model rejects, stated as a constant. Setting it shows the invariant that choice would break, with the trace that shows how.

| Rejected implementation | Constant | Breaks | Trace | States |
| --- | --- | --- | --- | --- |
| A write loads the file, then saves it later, with no lock between | `UnlockedWrites` | `NoLostWrite` | `Start, WriteRead, Start, WriteRead, WriteSave, WriteSave` | 4,309 |
| A launch saves the profile it used as `active_profile` | `PersistSelection` | `OldFileRoundTrips` | `Start, Launch` | 342 |
| A session's helper selects a profile again instead of reading its pin | `HelperFollowsActive` | `ExactlyOneActive`, `NoCredentialCrossing` | `Start, Launch, Helper` | 102,919 and 106,374 |
| An env-only profile whose variable is unset reads `$PRIZMAL_SWITCH_KEY` | `EnvOnlyFallsBack` | `EnvOnlyFromVar` | `Start, Launch` | 87,605 |
| `$PRIZMAL_SWITCH_KEY` outranks a named profile's stored key | `NamedReadsSwitchKey` | `NoCredentialCrossing` | `Start, Launch` | 47,285 |
| Every profile keeps its device key and token in `~/.prizmal` itself | `SharedDeviceDir` | `NoCredentialCrossing`, `LoginWritesOnlySelected` | `Start, WriteLocked` | 42,245 |
| `profile remove` removes the active profile and leaves `active_profile` naming it | `DanglingActive` | `ExactlyOneActive` | `StartTarget, WriteLocked` | 47,243 |
| An older CLI, before it kept unknown members, saves the file | `OldCliDropsUnknown` | `UnaskedMembersKept` | `Start, WriteLocked` | 47,237 |

`OldCliDropsUnknown` on an **old** file holds at 153,360 states: the members such a save deletes are already absent there. The wipe costs a file that holds profiles, which is the row above.

## What the model leaves out

- **The endpoint.** A profile's `base_url` is one value, and the file has no field a credential can carry to another host. The rule that `--url` and `$PRIZMAL_SWITCH_URL` must agree with a named profile's `base_url` is a check on the command line, not a state the file can reach.
- **The command line.** The model takes the selected profile as given by `--profile`, `$PRIZMAL_PROFILE` or `active_profile`; a parser bug that reads the wrong flag is outside it.
- **The token cache.** A device token's lifetime, its reuse margin and its refresh are today's code and unchanged; the model records only which profile's credential is in hand.
- **Deletion.** `profile remove` in the design deletes the profile's entry and leaves its device directory; the model has no filesystem.

## Bounds

Every run is exhaustive over its configuration: one named profile (`s`) or two (`s`, `p`), one or two processes, each process running at most one command, and the kinds, credentials, environment and initial files the model allows. The largest run is 153,360 distinct states; the whole suite takes about fifteen seconds. A bound of two profiles and two processes is what fits in memory, not what the design is limited to: every action is written over the set of profile names, so the same spec covers any number.
