# Launcher profiles

A machine that talks to two Prizmal Switches keeps one configuration and one credential. Reaching the second Switch means moving the endpoint and the key for a launch, and the device login has nowhere to live: the key and the token cache sit in one directory, and a token minted by one Switch is reused against the other while it has half its life left. A shell wrapper that swaps `~/.prizmal` for another directory bridges the gap by hand.

A profile names one Switch, one credential and one set of launch settings, and several profiles live in the file the CLI already reads. The default profile is the file as it stands today, so a machine that never adds a profile behaves exactly as it does now.

## One configuration per machine, today

### The file

`config.Path()` is `~/.prizmal/config.json`, in a `0700` directory, written `0600`. `config.Load` returns `ErrNoConfig` when the file is absent, and an error when it cannot be parsed. A top-level member the struct does not declare is warned about on load and written back unchanged, so a save does not delete an option this build does not model. `app_url` is retired: it loads, changes nothing, and the next save drops it.

The struct holds `version`, `base_url`, `api_key`, `default_model`, `check_updates` and `harnesses`, a map from an integration name to its launch arguments.

`api_key` takes three forms: a plain string, `{"env": "X"}`, or `{"command": "..."}`. `check_updates` is a pointer so an absent field reads as on and a saved `false` stays false.

### The endpoint

`--url`, then `$PRIZMAL_SWITCH_URL`, then `base_url`, then `https://api.prizmal.ai`. Every source that names a URL is validated before anything dials it, so a malformed value is refused rather than replaced with the default host.

### The credential

A launch resolves its credential in this order, and the announcement on stderr names the source, never the value:

1. A device token, when this machine is enrolled and the refresh succeeds. A `--api-key` flag suppresses device mode, so the operator's own credential wins over the enrollment.
2. `--api-key`.
3. A key pasted at the Sign in picker.
4. `$PRIZMAL_SWITCH_KEY`.
5. The file's `api_key`, resolved from its plain, env or command form. It is resolved only when neither the flag nor the variable already names a key, so a command form does not run when something above it wins.

A launch of a harness that cannot refresh a device token ignores device login and uses the key chain. A remote host with no credential is refused, and `--allow-unauthenticated` overrides that for debugging.

### The device login

`device.Dir()` is the directory of the config file, so there is one device key and one token cache per machine:

- `device.key` holds the 32-byte ed25519 seed, `0600`. The device id is derived from the public half, and the consent page shows its first eight hex characters as a fingerprint.
- `token.json` holds the cached bearer, its expiry, the lifetime the last refresh reported, and the sign-in deadline when the Switch sets one.

`HelperToken` reuses a cached token with at least half its lifetime left. Otherwise it signs a refresh with the key and asks the Switch. A 429 means a parallel helper won a refresh in the last 30 seconds, so it waits a second and re-reads the cache; a 503 reuses a cached token that has not expired. Every other failure is returned.

`enterDeviceMode` turns a working refresh into the launch's credential. When the refresh fails and a switch key from the flag, the environment or the file is already in hand, it warns and uses that key. When the sign-in deadline passed and a terminal is present, it opens the Sign in picker, which offers a browser re-approval, a pasted key, or the key already set. A revoked device retires the key at the next login.

### The helper

Claude Code, Codex, Pi and OpenCode obtain a device token by running `prizmal auth token`, a separate process. That process resolves the endpoint again, from `--url`, `$PRIZMAL_SWITCH_URL`, the file and the default host, so a launch pins the endpoint it resolved in the harness environment as `PRIZMAL_SWITCH_URL`. After the sign-in deadline the helper falls back to a static key from the flag, the variable or the file. A revoked or unknown device and a rate-limited refresh fail closed; a 503 reuses a cached token that has not expired.

### Every write

`config.Save` is the only writer of the file. Two commands call it:

- A pick saves `default_model`, and creates the file when the machine has none.
- The first run and the expired sign-in picker save a pasted key, and the first run creates the file with the default URL when it has to.

The device files are written by the login (the key, then the token), by every refresh that mints a token (launch, helper, relay, update check), and by a revocation, which moves or deletes the key and deletes the token. The update check writes `update-check.json` beside them.

No write takes a lock. `Load` and `Save` are separate calls, so two processes that save close together can each write a file built from the same read, and the later save loses the earlier one.

## The design

### The file

The top level stays the file an older CLI reads, and it is the profile named `default`. Two members are added:

```json
{
  "version": 1,
  "base_url": "https://api.prizmal.ai",
  "api_key": "sk-invented-production-0000",
  "default_model": "claude-tier-opus",
  "harnesses": {"claude": {"args": "--verbose"}},
  "check_updates": true,
  "active_profile": "staging",
  "profiles": {
    "staging": {
      "base_url": "https://api.staging.prizmal.ai",
      "device_login": true,
      "default_model": "claude-tier-sonnet"
    },
    "team-a": {
      "base_url": "https://api.example.test",
      "api_key": {"command": "op read op://vault/team-a/switch"},
      "harnesses": {"codex": {"args": "--sandbox workspace-write"}}
    },
    "sandbox": {
      "base_url": "http://127.0.0.1:8080",
      "api_key": {"env": "SANDBOX_SWITCH_KEY"}
    }
  }
}
```

A named profile carries four things:

- `base_url`, required: the Switch it belongs to.
- Exactly one of `device_login: true` or `api_key`, in the same three forms the default profile accepts. `device_login` names the profile's own device key and token, under `~/.prizmal/profiles/<name>/`.
- `default_model`, optional: the model a bare launch of this profile runs.
- `harnesses`, optional: the launch arguments for each integration, not inherited from the default profile.

`version` and `check_updates` stay at the top level: they describe the CLI on this machine, not a Switch.

A profile name is `[a-z0-9][a-z0-9-]{0,31}`, and `default` is reserved.

### Choosing a profile

`--profile NAME`, then `$PRIZMAL_PROFILE`, then `active_profile`, then `default`. An empty variable counts as unset. A name the file does not hold is an error that lists the names it does, so a typo never launches against the wrong Switch, and `prizmal profile use default` clears a name that a hand edit left behind.

```mermaid
flowchart TD
  A[prizmal claude] --> B{select a profile}
  B -->|flag, variable, active| C[profile entry]
  C --> D{credential kind}
  D -->|device_login| E[profiles/NAME/device.key]
  D -->|api_key| F[plain, env or command]
  E --> G[prizmal auth token]
  F --> H[Switch at base_url]
  G --> H
```

The launch pins the profile it selected for the session's helper, so the two paths on the right always name the same Switch.

`prizmal profile list` prints one line per profile: its name, its `base_url`, its credential kind and a star on the active one. It prints no key material.

`prizmal profile use NAME` writes `active_profile`. `prizmal profile use default` removes the member, so an old CLI reads the file it wrote. `prizmal profile remove NAME` deletes a named profile that is not active, and names the device directory it leaves behind: deleting an enrolled credential is the operator's call, not a side effect of removing a stanza.

A launch, `--list`, `--pick` and `login` all follow the same selection, so `prizmal --profile staging --list` prints the models the staging tenant serves.

### Resolving a credential

A named profile reads its own credential and nothing else. This is the seal that keeps a key exported in one shell from authenticating a launch aimed at another deployment.

| Kind | What the launch sends | `--api-key` | `$PRIZMAL_SWITCH_KEY` | After a failed device refresh |
| --- | --- | --- | --- | --- |
| `device_login` | A token refreshed with the profile's key | Refused | Not read | The launch stops; the picker offers a browser re-approval only |
| `api_key` plain or command | The resolved key | Refused | Not read | Not applicable |
| `api_key` env only | `$VAR`, and nothing when it is unset | Refused | Not read | Not applicable |
| default profile | Today's chain, unchanged | Wins | Wins after the flag | Falls back to a resolved key, as today |

Three rules make the seal explicit:

- `--api-key` on a named profile is an error that names `--profile default`, because a flag on the command line should not replace a credential the profile names.
- `$PRIZMAL_SWITCH_KEY` is not read for a named profile, and a launch says so in one line on stderr when the variable is set, so nobody wonders why a key they exported had no effect.
- A URL source that names another Switch than the profile's `base_url` is refused, naming both. A profile binds an enrolled device to the deployment that approved it, and moving the endpoint would carry the credential to a host that never approved it. For the default profile, the URL chain stays as it is.

A device profile never falls back to a switch key. Today's fallback exists so a session survives its sign-in deadline; a named profile has no key to fall back to, and a launch that cannot refresh stops with the message that names `prizmal login --profile NAME`.

### The device login per profile

The default profile keeps `~/.prizmal/device.key` and `token.json`, so an older CLI and this one agree on where the default credential lives. A named profile keeps both under `~/.prizmal/profiles/<name>/`, a `0700` directory with the same `0600` files. One device key per profile means one device row per deployment, one fingerprint to compare in the browser, and one token cache, so a token minted for staging can never be handed to production.

### The helper

A launch puts the profile it selected in the harness environment as `PRIZMAL_PROFILE`, for every profile including the default. The helper resolves the selection again, and `$PRIZMAL_PROFILE` ranks above `active_profile`, so a session keeps the profile it started with when the operator switches the active one. `prizmal auth token` therefore refreshes the pinned profile's key against the pinned profile's Switch, and a nested `prizmal` run inside the harness reads the same profile.

The endpoint pin stays for the default profile, whose URL can come from the command line.

### Writes

Every write to the file goes through one function that takes an exclusive lock on `~/.prizmal/config.lock`, loads the file, applies one change, writes a temporary file in the same directory, renames it into place, and releases the lock. `flock` and `LockFileEx` cover the two platforms. Reads stay lock-free, because a rename is atomic.

| Command | Member it writes |
| --- | --- |
| A pick, or the picker's save key | The selected profile's `default_model` |
| The first run, or the expired sign-in picker, with a pasted key | The selected profile's `api_key` |
| `login --profile NAME` on a profile that does not exist | `profiles.NAME`, holding `base_url` and `device_login: true` |
| `profile use NAME` | `active_profile` |
| `profile remove NAME` | Deletes `profiles.NAME` |

A launch writes nothing. The token cache is written per profile without the lock: it is a cache of one device's token, and the last write wins, as it does today.

`prizmal login --profile NAME --url URL` creates a named profile when it does not exist, so a machine can add the staging Switch in one command. A new profile needs the Switch it belongs to: `--url` or `$PRIZMAL_SWITCH_URL` becomes its `base_url`, and a login without either is refused. A login against a profile that holds a stored key is refused: the profile holds one credential kind, and replacing its kind is an edit, not a login. A login against the default profile behaves exactly as it does today. `--restore` and `--persist` write a harness configuration rather than this file, so a profile does not change them.

## Compatibility

An old file in this CLI has one profile, `default`, with every value where it is now. A launch, a pick and a login behave as they do today, `profile list` prints one line, and nothing is written until a command changes something.

A new file in an older CLI is the case the schema is shaped around. The older CLI reads the top level, warns about each of `profiles` and `active_profile` on every run, and keeps both on save: `v0.3.1` introduced that rule. It acts on the default profile and ignores `$PRIZMAL_PROFILE`, so a launch it starts authenticates as the default profile. A `v0.3.0` or earlier binary drops both members on its next save. For that reason the top level always holds the default profile's own settings and never a copy of the active profile's, and a machine that still runs an older binary keeps working on the default profile.

Before running an older binary on a machine that has profiles, keep a copy of the file. A pre-`v0.3.1` save rewrites it with the members that build knows.

## Moving a machine off the directory swap

The staging profile is one command away, and the production profile stays where it is:

```sh
prizmal login --profile staging --url https://api.staging.prizmal.ai
prizmal profile use staging
prizmal claude
prizmal profile use default
```

The login enrolls a new device key for the staging Switch, and the browser page shows its fingerprint for approval. The production key at `~/.prizmal/device.key` is untouched, so `profile use default` returns to it.

A machine whose `~/.prizmal` is a symlink today has one step before these: point the symlink back at the directory it started from, with the wrapper's own command for production. A profile's device files live under the directory the config file is in, and adding one while the symlink is in place would put them inside the directory the wrapper owns. The staging directory the wrapper kept can go once the Switch lists the new device as approved. Its old device key belongs to a device row the operator retires in the Switch, and it never reaches the new profile.

Once both deployments answer from one file, the wrapper has nothing left to do: the settings in its `config.json` become a profile stanza, its device key becomes that profile's enrollment, and the script can go.

## What the model checked

[`profiles/Profiles.tla`](profiles/Profiles.tla) models the file, the selection, both credential chains, the helper, and every write, and checks the design with everystate. The invariants are that an env-only profile resolves only from its variable, that `active_profile` names one existing profile and a session keeps its own, that an old file round-trips unchanged, that a save keeps every member no command asked to change, that a login writes only its selected profile, that no credential crosses profiles, and that no committed write is lost. All seven hold at the bounds in [the model's README](profiles/README.md), and each rejected implementation listed there breaks the invariant that rejects it.

## Assumptions

1. A named profile is sealed from `--api-key` and `$PRIZMAL_SWITCH_KEY`, and a URL that names another Switch is refused rather than ignored.
2. `default_model` and `harnesses` do not inherit from the default profile. A profile is a copy of today's configuration, not a layer over it.
3. The default profile keeps its device key and token cache where they are. A named profile keeps its own under `profiles/<name>/`.
4. `profile remove` leaves the device directory in place and prints its path.
5. `active_profile` changes only through `profile use`, and a launch never writes the file.
6. Every write to the file takes the lock, and the lock is advisory: a hand edit is not serialized with a running CLI.
