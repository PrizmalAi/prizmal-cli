# OpenCode

`prizmal opencode` launches OpenCode against the Prizmal Switch. OpenCode takes a whole config as an inline value, so the launch passes one in an environment variable rather than editing a file.

## Provider wiring

| What | Where |
|---|---|
| Provider, endpoint, key, models, selected model | the inline config in `OPENCODE_CONFIG_CONTENT` |
| Web search | `OPENCODE_CONFIG_DIR`, set to `~/.cache/prizmal/opencode`: a `plugin/` module on OpenCode 2.x, a `tool/` module on 1.x |
| Model catalog | `OPENCODE_MODELS_PATH`, an empty catalog in the same directory, so the launch's models are the only ones OpenCode offers |

The inline config declares the `prizmal` provider (`@ai-sdk/openai-compatible`), its endpoint, an `apiKey`, the model list, and `"model": "prizmal/<your-model>"`. The provider's `options.headers` carries the CLI's version as `x-prizmal-client-version` on every request, so the Switch can tell which CLI build a request came from. Without the CLI, nothing sends the header, and the Switch counts that as an unknown version. It also turns off OpenCode's built-in websearch tool, which posts to OpenCode's own hosted backends rather than the Switch.

The model list contains every name `prizmal --list` prints, so `/models` can switch to any of them during a session. The launch still starts on its own model. When the list is too long for one environment variable, the launch cuts it from the end and says so.

Each model also sets `limit.context` to 1,000,000, the window the Switch rules for every model, and `limit.output` to 32,000. Without `limit.context`, OpenCode assumes no window and doesn't compact a session until the provider refuses it. With it, OpenCode 2.x compacts at 850,000 tokens, the window less the 15 percent reserve it keeps, and starts the summary behind that compaction up to 60,000 tokens earlier.

## Web search

OpenCode 2.x has no `tool/` directory: a plugin registers the tool through `ctx.tool.transform`, and the launch writes `prizmal_search.ts` under `plugin/`. The plugin registers the tool with `options: { codemode: false }`. Without that option, OpenCode 2.x puts the tool behind its Code Mode `execute` tool, and the model's tool list does not show it. Either shape sends the query to the Switch's `/responses` endpoint with server-side web search, so no request goes to OpenCode's hosted search backends.

The launch requires 2.x, so that plugin is the shape every supported launch gets. The 1.x `tool/` module is written only when the installed release cannot be read, the one case the launcher still treats as 1.x; a 1.x install that reports its version is stopped with the upgrade offer below.

OpenCode loads every file in `plugin/`, so a file in `~/.cache/prizmal/opencode/plugin/` or `tool/` that an older prizmal generated and this build no longer writes would show as a failed plugin. Each launch removes those files. A file without prizmal's generated header is left alone.

Prizmal writes no OpenCode state. The model picker's Recent list, the prompt history and the interface toggles are OpenCode's own, in its usual state directory, and every project shares them. Your sessions, sign-ins and settings stay there too.

On a switch-key launch the key is a field in the inline config, which lives only in the variable for the life of the process and is never written to a file. The search tool also reads the key from `PRIZMAL_OPENCODE_SEARCH_KEY` on the child environment, so the key is on that environment too. A device-mode launch has no key to place in either; see Device login.

## API mode

OpenCode talks chat completions to the Switch by default. `prizmal --api responses opencode` uses the Responses API instead, through `@ai-sdk/openai`. OpenCode doesn't offer `--api anthropic`: the launch refuses it and names the APIs OpenCode supports.

## Model

`prizmal opencode` takes the model from `--model`, from the default an earlier `--pick` or the picker's `ctrl+s` saved, or from the picker. `prizmal opencode run` runs one message and exits, and a launch on a pipe has no terminal, so neither opens the picker: with no model named they stop with an error that lists the names `prizmal --list` prints.

An interactive launch that resumes a session continues on the model that session last used, even when `--model` names another. OpenCode itself does this, and OpenCode 2.x has no `--model` option for its interactive screen. Switch with `/models`. `prizmal opencode run --continue` runs on the model you name.

A launch also pins OpenCode's model catalog to an empty one, in `$OPENCODE_MODELS_PATH`. OpenCode's TUI reads the model from the inline config only once the prizmal provider is registered, and it submits a startup prompt as soon as its model list holds anything. OpenCode's own catalog would fill that list first, with its free models or with a provider whose key is in the environment, and the prompt would run there instead of on the Switch. With the catalog empty, the launch's own models are the only ones to pick, and the prompt waits for the Switch model.

## Device login

OpenCode can refresh a device token during a session, so a `prizmal opencode` launch runs in device mode on a machine signed in with a device key.

Device mode puts no key in the inline config. The launch writes a small plugin to `~/.cache/prizmal/opencode/plugin/prizmal_auth.ts`, the directory `OPENCODE_CONFIG_DIR` already names for the search plugin. Its `Plugin.define` setup registers the `model.request` session hook, which runs `prizmal auth token` before every request to the `prizmal` provider and sets the `Authorization` header from what it prints, so a session that outlives one device token keeps working. The command reuses a cached token until it is close to expiry, so most requests cost one short subprocess. If the command fails, the request goes out with no header and the Switch answers `401`. The plugin holds a command, not a key, and a launch that is not in device mode removes it. The search tool does the same: in device mode it runs `prizmal auth token` for each search instead of reading a key from the environment.

The launch needs OpenCode 2.4.3 or later. An older install stops the launch with an upgrade offer, and a 1.x install upgrades to the 2.x line with `opencode upgrade --major`.

## Restore

OpenCode has nothing to restore: the launch writes no provider config and no OpenCode state.

## Run OpenCode without the Prizmal CLI

OpenCode reads its config from a file at `~/.config/opencode/opencode.json`, or from `OPENCODE_CONFIG_CONTENT` for one launch. Point it at the Switch with a provider block:

```json
{
  "$schema": "https://opencode.ai/config.json",
  "provider": {
    "prizmal": {
      "npm": "@ai-sdk/openai-compatible",
      "name": "Prizmal",
      "options": {
        "baseURL": "https://api.prizmal.ai/v1",
        "apiKey": "sk-..."
      },
      "models": {
        "your-model": {
          "name": "your-model",
          "limit": { "context": 1000000, "output": 32000 }
        }
      }
    }
  },
  "model": "prizmal/your-model"
}
```

Then launch OpenCode:

```bash
opencode
```

A config file holds the key in plain text. To keep it off disk, export the whole config for one launch instead, and substitute your key with `$PRIZMAL_SWITCH_KEY` in the shell:

```bash
printf '{}\n' > "$HOME/.cache/prizmal/opencode/models-dev.json"
export PRIZMAL_SWITCH_KEY=sk-...
OPENCODE_MODELS_PATH="$HOME/.cache/prizmal/opencode/models-dev.json" \
OPENCODE_CONFIG_CONTENT="$(jq -c --arg k "$PRIZMAL_SWITCH_KEY" '.provider.prizmal.options.apiKey = $k' opencode.json)" opencode
```

`OPENCODE_MODELS_PATH` is the part that keeps the TUI from running its first prompt on another provider's model, which OpenCode's own catalog would otherwise offer before the prizmal provider loads.

`prizmal opencode` sets this up for the session. It also gives a model the Switch reports with `reasoning: true` the efforts `low`, `medium`, `high` and `max`, as variants that set `reasoningEffort`. For such a model, a manual entry adds `"reasoning": true` and this map:

```json
"variants": {
  "low": { "reasoningEffort": "low" },
  "medium": { "reasoningEffort": "medium" },
  "high": { "reasoningEffort": "high" },
  "max": { "reasoningEffort": "max" }
}
```

OpenCode 2.x's `run` has no `--variant` flag, and it takes the variant on the model instead, as `opencode run -m prizmal/your-model#high`. `prizmal opencode -- run --variant high` passes the same model reference for you. It names the launch's model on the command line, adds a web search tool that goes through the Switch, and installs OpenCode when its binary is missing.
