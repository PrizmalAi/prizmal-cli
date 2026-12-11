# Pi coding agent

`prizmal pi` launches Pi against the Prizmal Switch and writes nothing in your Pi configuration. `~/.pi/agent/models.json` and `~/.pi/agent/settings.json` are byte for byte what they were before the launch, and a bare `pi` afterwards starts on the provider it started on before.

## What a launch configures

| What | Where |
|---|---|
| Endpoint, model list, window and output budget, headers | `$PRIZMAL_PI_PROVIDER`, one JSON object the launch's extension reads |
| Credential | `$PRIZMAL_SWITCH_KEY`, which the provider config's `"apiKey": "$PRIZMAL_SWITCH_KEY"` refers to. A device login names no key and runs `prizmal auth token` instead |
| Pi's own write-backs: a `/model` switch, a setting, a trust decision | the launch's agent directory, named by `$PI_CODING_AGENT_DIR` |
| Session transcripts, and the path Pi records for them | your own `~/.pi/agent/sessions`, named by `$PI_CODING_AGENT_SESSION_DIR` |
| Default model, and the scope that `/model`'s scoped tab and `ctrl+p` use | the launch's copy of `settings.json`: `defaultProvider` is `prizmal`, `defaultModel` is the launched model, and `enabledModels` is `["prizmal/*"]` |

The launch's provider exists for the life of the session, so there is no configuration file to leave behind. The one file a launch writes is the extension's own source, in a temporary directory that goes when Pi exits; the provider it registers comes from the environment.

The provider config names the key variable and never holds the key. The client version goes in the provider's headers as a literal, so a request carries it whatever your `models.json` says.

A launch registers every model the Switch serves, not only the one it runs, because Pi's `/model` lists what its provider holds. Entries of yours under the `prizmal` provider keep their fields and their place in that list, and every other provider is read from your `models.json` unchanged.

## What the launch keeps out of your config

Pi writes to its agent directory on its own: a `/model` switch saved with `ctrl+s`, a `/settings` change, a `/trust` decision. A launch therefore runs Pi with `PI_CODING_AGENT_DIR` pointing at a directory of its own. Every entry of `~/.pi/agent` is linked into it — your `extensions/`, `skills/`, `prompts/`, `themes/`, `auth.json`, `models-store.json`, `trust.json`, `sessions/` — so they load and record exactly as they do from a bare `pi`. Credentials you stored with `pi` stay in your own `auth.json`, which the launch links and never writes. Only `settings.json` and `models.json` are copies, and they are the launch's: a `/model` switch inside a launch changes the session, not your files.

The copy replaces your `enabledModels` with `["prizmal/*"]`, so the scoped tab lists the Switch's models and no other provider's, whatever scope you keep for a bare `pi`. The "all" tab still lists every provider Pi has configured. To get the same scope without `prizmal`, set `"enabledModels": ["prizmal/*"]` in the `settings.json` the session reads.

Two consequences follow. A setting or a scope you change inside a launch goes with it, the same deal the launch already makes with its extension. And a `pi install` inside a launch is not kept, because packages live in `settings.json`. Run `pi install` in a bare `pi` when you mean to keep it.

## Sessions and resume

A session's transcript is the one thing a launch writes that has to outlive it, so the launch points Pi's session directory at the one a bare `pi` uses for the same working directory: `~/.pi/agent/sessions/<working directory>`, named by `$PI_CODING_AGENT_SESSION_DIR`. Pi records the transcript's absolute path, and whatever resumes the session hands that path back to a later launch, so it stays valid after the launch that wrote it exits. A transcript started through `prizmal` appears in a bare `pi`'s session picker beside the ones it wrote itself.

A launch leaves the choice alone when you make one: `--session-dir`, `PI_CODING_AGENT_SESSION_DIR`, or a `sessionDir` in your `settings.json` is used as you set it.

An earlier `prizmal` kept the session directory inside its own temporary directory, so the path it recorded stopped existing when the launch ended. A launch recognizes such a path, one whose launch directory is named `prizmal-pi-*`, in `--session` and `--fork`, and resolves it in your sessions directory, where the transcript sits under the same file name. The resume then opens the transcript instead of starting an empty session.

## `--persist`

`prizmal --persist pi` is the explicit, permanent form: it writes the provider into `~/.pi/agent/models.json` with a backup, and sets `defaultProvider` and `defaultModel` in `~/.pi/agent/settings.json`. If you run pi with `PI_CODING_AGENT_DIR` set, `--persist` and `--restore` use that directory, the one your bare `pi` reads. The entry names the key as `"apiKey": "$PRIZMAL_SWITCH_KEY"`, so it holds a reference and never the key, and a bare `pi` then runs on it once `PRIZMAL_SWITCH_KEY` is exported. The entry names no other variable: an older `prizmal` wrote `x-prizmal-client-version: "$PRIZMAL_CLIENT_VERSION"` there, and Pi 1.6.0 refuses to send a request whose referenced variable is unset, so a persisted entry no longer carries that header and the launch sends the version itself. `prizmal --restore pi` removes what `--persist` wrote.

A `models.json` an older `prizmal` launch wrote still holds that entry, and a bare `pi` fails on it with `Failed to resolve provider "prizmal" header "x-prizmal-client-version"`. A launch says so and names the command to run: `prizmal --restore pi`.

Each model entry states a `contextWindow` and a `maxTokens`. Pi budgets the session and compacts from the declared window, and it sends the declared output budget as the request's maximum. The Switch's catalog doesn't report a window, so the launch states one rather than leaving Pi's 128000 default, which would compact a session at a fraction of the 1M window the Switch serves. Set `HARNESS_CONTEXT_LENGTH` to override the window for a model whose real one differs. The output budget is the whole window, the most any route allows, and the Switch caps each request to the limit of the route that serves it.

## Model

`prizmal pi` takes the model from `--model`, from the default an earlier `--pick` or the picker's `ctrl+s` saved, or from the picker. `prizmal pi --print` runs one prompt and exits, and a launch on a pipe has no terminal, so neither opens the picker: with no model named they stop with an error that lists the names `prizmal --list` prints.

## Device login

Pi can refresh a device token during a session, so a `prizmal pi` launch runs in device mode on a machine signed in with a device key.

Device mode has no key to export. Pi reads a provider's `apiKey` fresh for every request when the value is a command preceded by `!`. The launch points the provider's `apiKey` at `!prizmal auth token`, so Pi runs that helper for each credential it needs and gets a fresh device token rather than a launch-time one that expires mid-session. The provider config and the extension hold no key and no token.

The command path is the running `prizmal` binary, quoted, so Pi finds it whether or not `prizmal` is on your `PATH`.

Pi's `--extension` adds to the extensions Pi discovers rather than replacing them. Your own extensions, from `~/.pi/agent/extensions`, a project's `.pi/extensions`, or an installed Pi package, load on a launch exactly as they do on a bare `pi`.

## Turn cost

Pi's footer shows a turn's cost from the per-token `cost` rates in its provider entry. The Switch picks the serving model for each turn, so no fixed rate is right, and Pi leaves the cost at 0.

Every `prizmal pi` launch loads the extension above, and the extension reads the charge the Switch sends on the last chunk of a turn: `usage.charged_total_pico` (dollars times 10^12), or `usage.cost` in dollars when the first is absent. It sets that message's cost to the charge, so the footer shows what the Switch billed. A turn with no charge, as on a free tenant, keeps Pi's own figure.

This needs Pi 0.99.0 or later, which added the `provider_stream_event` hook the extension reads. On an older Pi (tested on 0.77.0 and 0.87.1) the launch still works and the footer cost stays at 0. To get the same footer without `prizmal`, load an extension that does the same from a `--extension` flag or `~/.pi/agent/extensions`.

## Restore

```bash
prizmal --restore pi
```

Pi's restore removes the prizmal provider from `~/.pi/agent/models.json`, including any key an older prizmal wrote into it, and puts back the default provider and model you had before the first launch. It also drops every `prizmal/*` row from `enabledModels`, the list that decides what a session starts with when it is non-empty: Pi adds a row there when you switch models, and a row left behind keeps Pi pointed at a provider the restore removed. Providers and settings prizmal doesn't manage are left as they were. On a machine prizmal never configured, `--restore` reports that there is nothing to restore.

## Run Pi without the Prizmal CLI

Pi reads its providers from `~/.pi/agent/models.json`. With a switch key, export it as `PRIZMAL_SWITCH_KEY` and add the prizmal provider to that file:

```json
{
  "providers": {
    "prizmal": {
      "baseUrl": "https://api.prizmal.ai/v1",
      "api": "openai-completions",
      "apiKey": "$PRIZMAL_SWITCH_KEY",
      "models": [
        { "id": "your-model", "contextWindow": 1000000, "maxTokens": 1000000 }
      ]
    }
  }
}
```

Then launch Pi on that provider:

```bash
pi --provider prizmal --model your-model
```

The `"$PRIZMAL_SWITCH_KEY"` value is a reference rather than the key, so this file doesn't contain your switch key.

The `contextWindow` and `maxTokens` on each model matter, for the reason under `--persist` above.

With a device login instead, there is no key to export. Pi reads a provider's `apiKey` fresh for each request when the value is a command preceded by `!`, so point it at the CLI's device-token helper:

```json
{
  "providers": {
    "prizmal": {
      "baseUrl": "https://api.prizmal.ai/v1",
      "api": "openai-completions",
      "apiKey": "!prizmal auth token",
      "models": [
        { "id": "your-model", "contextWindow": 1000000, "maxTokens": 1000000 }
      ]
    }
  }
}
```

`prizmal pi` does this for the session without touching your config: it loads an extension from a temporary directory, and puts the provider that extension registers in `$PRIZMAL_PI_PROVIDER`. The directory goes when Pi exits. The command path is the running `prizmal` binary, quoted, so Pi finds it whether or not `prizmal` is on your `PATH`.

`prizmal pi` adds a few things these files leave out:

- It declares each model's window and output budget, as the examples above do.
- It sets `"reasoning": true` on a model the Switch's `GET /v1/models` reports with `reasoning: true`, so `--thinking` takes effect. Add the same field to a manual entry for such a model.
- The extension's provider is the only prizmal provider a launch loads, whatever the credential; your own models under the `prizmal` provider appear in it, and a `/model` switch inside a launch does not outlive the session.
- It loads the extension that shows the Switch's turn charge in Pi's footer, as described under Turn cost.
- It updates an older Pi that reads a provider's key only once, rather than for each request.
- It installs Pi when the `pi` binary is missing.
