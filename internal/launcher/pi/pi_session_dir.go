package pi

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// piSessionsDirEnv names the variable Pi reads its session directory from. The
// directory a session is written to is the one value a launch must not keep in
// its own temporary directory: Pi records the absolute path of the session file
// it writes, and whatever restarts or resumes that session — the resume command
// Pi prints, a wrapper holding the session — hands the path back to a later
// launch. A path inside the launch directory stops existing when the launch
// ends, and Pi answers a missing session file by starting an empty session in a
// directory it recreates.
//
// So the launch points Pi at the directory a bare pi writes for the same
// working directory: <user agent dir>/sessions/<encoded cwd>. A transcript a
// launch wrote and one a bare pi wrote sit in the same place, and a bare pi's
// session picker lists both.
const piSessionsDirEnv = "PI_CODING_AGENT_SESSION_DIR"

// piSessionDirName is Pi's own name for one working directory's session
// directory: the absolute path with its leading separator dropped, and every
// separator and colon turned into a dash, wrapped in double dashes. Pi derives
// it from Node's process.cwd(), the path the kernel reports for the working
// directory, and piSessionCwd resolves the launch's own path the same way so
// the two agree.
//
// The name is Pi's encoding rather than an interface the two programs share, so
// a Pi release that changed it would split them. The cost of being wrong is a
// directory beside the one a bare pi lists, per working directory; the
// transcripts themselves stay permanent either way.
func piSessionDirName(cwd string) string {
	name := strings.ReplaceAll(cwd, string(filepath.Separator), "-")
	name = strings.ReplaceAll(name, ":", "-")
	return "--" + strings.TrimPrefix(name, "-") + "--"
}

// piSessionCwd is the working directory Pi names its session directory after:
// the kernel's path for it, with every symlink resolved, which is what Node's
// process.cwd() returns. os.Getwd prefers $PWD, which a shell leaves logical
// when the operator reached the directory through a symlink, so a launch in
// ~/src -> /mnt/src would name a directory a bare pi never writes to. Windows
// needs no resolution: GetCurrentDirectoryW, which both programs read, reports
// the same path to each.
func piSessionCwd() (string, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	if runtime.GOOS == "windows" {
		return cwd, nil
	}
	if resolved, err := filepath.EvalSymlinks(cwd); err == nil {
		return resolved, nil
	}
	return cwd, nil
}

// piLaunchSessionDir is the session directory a launch hands Pi, or "" when the
// operator chose one. Pi resolves --session-dir, then the variable, then the
// setting, and a launch that set any of them against the operator's choice
// would move their sessions.
//
// The user's settings are checked because the launch's copy of that file
// carries a sessionDir setting forward, and the variable would outrank it.
func piLaunchSessionDir(userAgentDir string, extra []string) string {
	if userAgentDir == "" {
		return ""
	}
	if os.Getenv(piSessionsDirEnv) != "" {
		return ""
	}
	if userSelectsSessionDir(extra) {
		return ""
	}
	if piSettingsNameSessionDir(userAgentDir) {
		return ""
	}
	cwd, err := piSessionCwd()
	if err != nil {
		return ""
	}
	return filepath.Join(userAgentDir, "sessions", piSessionDirName(cwd))
}

// userSelectsSessionDir reports whether the operator's passthrough args name a
// session directory. As with the provider scan, only Pi's own option section
// counts, and the flag has no short form and no "=" spelling.
//
// An empty value is no choice: Pi treats it as falsy and falls through to the
// next source, which is the launch's variable.
func userSelectsSessionDir(args []string) bool {
	for i, arg := range args {
		if arg == "--" {
			return false
		}
		if arg == "--session-dir" && i+1 < len(args) && args[i+1] != "" {
			return true
		}
	}
	return false
}

// piSettingsNameSessionDir reports whether the user's settings.json names a
// session directory. A file that cannot be read or parsed counts as naming one:
// the launch cannot tell, and leaving the operator's sessions where they are is
// the safe answer.
//
// A value Pi would treat as falsy — null, false, 0 or an empty string — is no
// choice at all: Pi falls through to the next source for it, and the launch's
// variable is that source.
func piSettingsNameSessionDir(userAgentDir string) bool {
	data, err := os.ReadFile(filepath.Join(userAgentDir, piSettingsName))
	if err != nil {
		return !os.IsNotExist(err)
	}
	var settings map[string]any
	if json.Unmarshal(data, &settings) != nil {
		return true
	}
	switch value := settings["sessionDir"].(type) {
	case nil:
		return false
	case bool:
		return value
	case float64:
		return value != 0
	case string:
		return value != ""
	default:
		return true
	}
}

// piLaunchArgsWithSessionPaths returns extra with every session path Pi
// recorded under a launch directory re-rooted at sessionDir. It walks Pi's own
// option section and stops at the "--" separator, after which every token is a
// file or message text.
func piLaunchArgsWithSessionPaths(extra []string, sessionDir string) []string {
	if sessionDir == "" {
		return extra
	}
	out := make([]string, len(extra))
	copy(out, extra)
	for i, arg := range extra {
		if arg == "--" {
			return out
		}
		if (arg == "--session" || arg == "--fork") && i+1 < len(out) {
			out[i+1] = piResolveRecordedSessionPath(out[i+1], sessionDir)
		}
	}
	return out
}

// piResolveRecordedSessionPath returns where a session path Pi recorded resolves
// for this launch.
//
// Pi records the file it wrote, and a launch before this one had Pi write under
// its own directory: <temp>/prizmal-pi-*/agent/sessions/<encoded cwd>/<file>.
// That directory goes when the launch ends, and Pi's answer to a --session path
// that does not exist is a new, empty session in a directory it recreates, so
// the resume silently loses the history it was asked for. The tail of the
// recorded path is the encoded working directory and the file name, which is
// exactly what sits under the user's sessions directory, so the path is
// re-rooted there. The whole tail is kept: the transcript sits under the
// directory the cwd had when the launch recorded it, which is not necessarily
// the directory this launch runs in.
//
// Anything else — a session id, a path under a live launch, a path elsewhere on
// disk — is left as it is.
func piResolveRecordedSessionPath(path, sessionDir string) string {
	const launchName = "prizmal-pi-"
	sep := string(filepath.Separator)
	agentSessions := sep + "agent" + sep + "sessions" + sep
	// A launch directory is named by MkdirTemp, and MkdirTemp never puts a
	// separator in a name, so the segment right after "prizmal-pi-" is the whole
	// name and must be followed directly by the agent directory. A component
	// that starts with the name without being a whole segment, or a whole
	// segment that is not a launch directory, is a false start: the scan moves
	// on to the next occurrence rather than giving up on the path.
	at := strings.Index(path, launchName)
	for at >= 0 {
		head := path[:at]
		if head == "" || strings.HasSuffix(head, sep) {
			rest := path[at+len(launchName):]
			if cut := strings.Index(rest, sep); cut > 0 {
				if tail, ok := strings.CutPrefix(rest[cut:], agentSessions); ok && tail != "" {
					// The tail names the encoded working directory and the file,
					// relative to the user's sessions directory, which is the
					// parent of this launch's session directory.
					return filepath.Join(filepath.Dir(sessionDir), tail)
				}
			}
		}
		next := strings.Index(path[at+len(launchName):], launchName)
		if next < 0 {
			return path
		}
		at += len(launchName) + next
	}
	return path
}
