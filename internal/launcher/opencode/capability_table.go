package opencode

// majorCapabilities is what one OpenCode major supports, consulted instead
// of scattering `major == openCodeMajor2` checks through the launch code.
// The zero value is the 1.x row: every field here is something 2.x gains or
// 2.x loses relative to 1.x, never the other way around.
type majorCapabilities struct {
	// effectAuthPlugin selects the 2.x `Plugin.define({ id, setup })`
	// device-auth plugin, registering `session.model.request`. False
	// selects the 1.x `chat.headers` plugin.
	effectAuthPlugin bool

	// declaresToolCall is set for a major whose config migration reads a
	// model entry's "tool_call" field (OpenCode 2.x). buildModelEntries sends
	// it to a major with this set.
	declaresToolCall bool
}

// capabilitiesByMajor is the one capability table, keyed by major. A major
// absent from it (openCodeMajorUnknown, or any future major this launcher
// does not yet know) falls back to the 1.x row in capabilitiesFor, matching
// resolveOpenCodeMajor's own fail-open rule.
var capabilitiesByMajor = map[openCodeMajor]majorCapabilities{
	openCodeMajor1: {},
	openCodeMajor2: {
		effectAuthPlugin: true,
		declaresToolCall: true,
	},
}

// capabilitiesFor returns major's row, or the 1.x row for a major the table
// does not carry.
func capabilitiesFor(major openCodeMajor) majorCapabilities {
	if c, ok := capabilitiesByMajor[major]; ok {
		return c
	}
	return capabilitiesByMajor[openCodeMajor1]
}
