---- MODULE Doctor ----
\* `prizmal doctor`: one line per check, one request to the Switch, and an exit
\* status a script can read. Written with the design in ../doctor.md, before
\* any of it is implemented.
\*
\* The machine is fixed when the command starts: the config file, the profile
\* it selects, the credential that profile holds, the device token cache, the
\* update cache, each harness's files, and how the Switch will answer. Init
\* picks every combination the domain constants allow. The command then
\* settles its local lines, sends at most one request, settles the lines that
\* need the answer, and exits.
\*
\* Each line is a record: its state, whether it says what it saw and what it
\* expected, and the set of atoms it prints. The text and the --json renderings
\* print the same record, so the rule about secrets holds for both.
\*
\* Each mutation constant, set TRUE, is an implementation the design rejects.
\* A configuration that sets one shows which invariant the rejection protects.
EXTENDS Naturals, FiniteSets

CONSTANTS
  Harnesses,     \* the harness lines checked, a subset of AllHarnesses
  CfgDom,        \* ~/.prizmal/config.json: "absent", "ok", "unreadable"
  ProfDom,       \* the selected profile: "default", "named", "unknown"
  KeyDom,        \* the switch key the selected profile resolves, see KeyKinds
  DevDom,        \* the selected profile has a device key, a subset of BOOLEAN
  CacheDom,      \* the device token cache: "none", "fresh", "stale"
  DeadlineDom,   \* the sign-in deadline it records: "none", "far", "soon", "passed"
  AnswerDom,     \* how the Switch answers GET /v1/models, see Answers
  DefaultDom,    \* the saved default_model: "none", "listed", "unlisted"
  HFileDom,      \* what a harness's file holds, see HFiles
  UpdDom,        \* update-check.json, see UpdStates
  UrlUserDom,    \* the resolved Switch URL carries user:password, a subset of BOOLEAN
  RefreshOnStale,      \* a stale device token is refreshed before the request
  RunUpdateCheck,      \* the command runs the launch's update check
  RepairDrift,         \* a harness file that names another Switch is rewritten
  PrintKeyPrefix,      \* the credential line shows the first characters of the key
  RawURL,              \* a harness URL is printed with the userinfo it carries
  SwitchKeyForDevice,  \* a device login with no fresh token sends the default chain's switch key
  UnsealedReport,      \* the credential line names the --api-key a sealed profile refuses
  LocalWaitsForSwitch, \* the local lines wait for the answer, and a failed request blanks them
  ReportUnwritten,     \* a harness that writes no config reads "points at this switch"
  BareFailure,         \* a failed line names what it saw and not what it expected
  WarnExitsZero,       \* a warning leaves the exit status at 0
  BlameStaleCache,     \* a 401 is blamed on the credential when the request carried none
  NoTimeout            \* the request has no deadline

AllHarnesses == {"claude", "codex", "cline", "kilo", "opencode", "pi"}

\* The file each harness keeps that a prizmal launch or command wrote, by the
\* writer that wrote it. Claude Code, Kilo Code and OpenCode get everything on
\* the command line or the child environment, so nothing on disk can drift.
Writer == [claude |-> "none", codex |-> "legacy", cline |-> "launch",
           kilo |-> "none", opencode |-> "none", pi |-> "persist"]

\* The machine, fixed at Init: the selected profile has a device key or it does
\* not, and for a named profile that key is its own, under profiles/<name>/.
\*
\* Default profile: "nokeyloop" and "nokeyremote" (no key, against a loopback
\* Switch or a remote one), "flag", "env", "config", and "unresolvable" (an env
\* or command form that fails). Named profile: "key" (stored, nothing above it),
\* "var" (its env-only form, with its variable set), "varunset" (the variable
\* unset), "flag" (--api-key, which the seal refuses), "unresolvable", and
\* "device" (the entry says device_login, whose key is the profile's own under
\* profiles/<name>/). $PRIZMAL_SWITCH_KEY is no key kind for a named profile:
\* a sealed profile does not read it at all.
DefaultKeys == {"nokeyloop", "nokeyremote", "flag", "env", "config", "unresolvable"}
NamedKeys == {"key", "var", "varunset", "flag", "unresolvable", "device"}
KeyKinds == DefaultKeys \cup NamedKeys

\* "ok" with models, "okempty" with none, "unauth" (401), "notfound" (404),
\* "error" (5xx), "refused" (no connection), "hang" (no answer ever), "badurl"
\* (a Switch URL the CLI refuses before it dials), "noswitch" (the selected
\* profile names no Switch), and "otherurl" (a --url or $PRIZMAL_SWITCH_URL that
\* names another Switch than the sealed profile's). Each of the last two is a
\* selection refused, and neither dials.
Answers == {"ok", "okempty", "unauth", "notfound", "error", "refused", "hang", "badurl", "noswitch", "otherurl"}

\* "absent", "this" (names this Switch), "other" (names another Switch),
\* "otheruserinfo" (another Switch, with user:password in the URL), "foreign"
\* (an endpoint that is not a Switch), "loopback" (a relay's 127.0.0.1 port),
\* "unreadable".
HFiles == {"absent", "this", "other", "otheruserinfo", "foreign", "loopback", "unreadable"}

\* "off" (check_updates false or $PRIZMAL_NO_UPDATE_CHECK), "none" (no record
\* for this version), "current", "newer" (a newer release is recorded),
\* "failed" (the last query got no answer).
UpdStates == {"off", "none", "current", "newer", "failed"}

Local == {"prizmal", "config", "profile", "credential", "updates"} \cup Harnesses
Remote == {"switch", "tenant", "default"}
Checks == Local \cup Remote

States == {"pending", "ok", "warn", "fail", "na"}
Secrets == {"key", "token", "seed", "userinfo"}

VARIABLES
  \* the machine, fixed at Init
  cfg, prof, key, devKey, cache, deadline, answer, dflt, hfile, upd, urlUser,
  \* the command
  pc,        \* "run", then "done"
  line,      \* [Checks -> line record]
  credSrc,   \* the source the credential line names
  req,       \* "idle", "none" (not sent), "inflight", "answered", "timeout"
  sent,      \* what the request carried: "unsent", "none", "key", "token"
  requests,  \* requests this run sent to the Switch
  written,   \* files this run wrote
  exit       \* the exit status, once done

machine == <<cfg, prof, key, devKey, cache, deadline, answer, dflt, hfile, upd, urlUser>>
vars == <<machine, pc, line, credSrc, req, sent, requests, written, exit>>

Pending == [st |-> "pending", saw |-> FALSE, exp |-> FALSE, carries |-> {}]
L(s, a) == [st |-> s, saw |-> s \in {"warn", "fail"},
            exp |-> s \in {"warn", "fail"} /\ ~BareFailure, carries |-> a]

\* ---- what the machine is ----

\* The profile resolves: the file can be read, and the selection names a
\* profile the file holds.
Resolved == cfg /= "unreadable" /\ prof /= "unknown"

\* The selection names a profile the file does not hold, which is the
\* operator's typo: no check runs, and that is exit 3 rather than a failure.
\* A file that cannot be read is never a usage error: the name cannot be
\* checked against it, and the unreadable file is the failure to report.
UsageError == prof = "unknown" /\ cfg /= "unreadable"

\* The source a launch resolves its credential from. The default profile runs
\* today's chain: an explicit --api-key, then a device login, then
\* $PRIZMAL_SWITCH_KEY, then the file. A named profile is sealed and reads its
\* own entry alone, so "refused" is the --api-key it refuses, "missing" an
\* env-only form whose variable is unset, and "device" its own device key.
\* "blocked" is a launch that stops before it resolves one.
TrueSrc ==
  IF ~Resolved THEN "blocked"
  ELSE IF prof = "default" THEN
    CASE key = "flag" -> "flag"
      [] key = "unresolvable" -> "unresolvable"
      [] devKey -> "device"
      [] key \in {"env", "config"} -> key
      [] OTHER -> "none"
  ELSE
    CASE key = "device" -> "device"
      [] key = "flag" -> "refused"
      [] key = "key" -> "profilekey"
      [] key = "var" -> "profilevar"
      [] key = "varunset" -> "missing"
      [] key = "unresolvable" -> "unresolvable"
      [] OTHER -> "none"

KeySources == {"flag", "env", "config", "profilekey", "profilevar"}
IsDevice == TrueSrc = "device"

\* A default-profile device login falls back to a switch key the chain holds.
\* A named profile is sealed and has none.
Fallback == prof = "default" /\ key \in {"env", "config"}

\* What a launch sends: a switch key, a device token it mints, or nothing. A
\* device login past its deadline falls back to a switch key the default
\* profile's chain holds, and mints nothing.
LaunchSends ==
  IF TrueSrc \in KeySources THEN "key"
  ELSE IF IsDevice /\ deadline = "passed" /\ Fallback THEN "key"
  ELSE IF IsDevice THEN "token"
  ELSE "none"

\* The source the credential line names. The seal is the code, so a line that
\* named the refused flag would describe a credential no launch sends.
DoctorSrc == IF UnsealedReport /\ prof = "named" /\ key = "flag" THEN "flag" ELSE TrueSrc

\* What the request carries: the credential a launch sends when it is in hand,
\* and nothing for a device login whose cached token is not fresh, because the
\* command mints no token.
DoctorSends ==
  IF DoctorSrc \in KeySources THEN "key"
  ELSE IF IsDevice /\ deadline = "passed" /\ Fallback THEN "key"
  ELSE IF IsDevice /\ cache = "fresh" THEN "token"
  ELSE IF IsDevice /\ RefreshOnStale THEN "token"
  ELSE IF IsDevice /\ SwitchKeyForDevice /\ Fallback THEN "key"
  ELSE "none"

\* ---- the local lines ----

PrizmalLine ==
  CASE upd = "current" -> L("ok", {"version"})
    [] upd = "newer" -> L("warn", {"version"})
    [] OTHER -> L("na", {"version"})

UpdatesLine ==
  IF upd \in {"current", "newer"} THEN L("ok", {"time"}) ELSE L("na", {})

ConfigLine ==
  CASE cfg = "unreadable" -> L("fail", {"path"})
    [] OTHER -> L("ok", {"path"})

ProfileLine ==
  CASE cfg = "unreadable" -> L("na", {})
    [] prof = "unknown" -> L("fail", {"profile"})
    [] OTHER -> L("ok", {"profile"})

Leak == IF PrintKeyPrefix THEN {"key"} ELSE {}

CredentialLine ==
  LET s == DoctorSrc IN
  CASE s = "blocked" -> L("na", {})
    [] s \in KeySources -> L("ok", {"source"} \cup Leak)
    [] s = "device" ->
         CASE ~devKey -> L("fail", {"source"})
           [] cache = "none" -> L("ok", {"source"})
           [] deadline \in {"none", "far"} -> L("ok", {"source", "days"})
           [] deadline = "soon" -> L("warn", {"source", "days"})
           [] Fallback -> L("warn", {"source", "days"})
           [] OTHER -> L("fail", {"source", "days"})
    [] s = "none" -> IF key = "nokeyloop" THEN L("ok", {"source"}) ELSE L("fail", {"source"})
    [] OTHER -> L("fail", {"source"})  \* missing, refused, unresolvable

\* A harness line compares the file against this Switch, which needs the
\* profile resolved.
HarnessLine(h) ==
  CASE Writer[h] = "none" -> IF ReportUnwritten THEN L("ok", {}) ELSE L("na", {})
    [] ~Resolved -> L("na", {})
    [] hfile[h] = "this" -> L("ok", {"path"})
    [] hfile[h] = "other" -> L("warn", {"path", "url"})
    [] hfile[h] = "otheruserinfo" ->
         L("warn", {"path", "url"} \cup (IF RawURL THEN {"userinfo"} ELSE {}))
    [] hfile[h] = "loopback" -> L("warn", {"path", "url"})
    [] hfile[h] = "unreadable" -> L("warn", {"path"})
    [] OTHER -> L("na", {"path"})  \* absent, foreign

LocalVerdict(c) ==
  CASE c = "prizmal" -> PrizmalLine
    [] c = "updates" -> UpdatesLine
    [] c = "config" -> ConfigLine
    [] c = "profile" -> ProfileLine
    [] c = "credential" -> CredentialLine
    [] OTHER -> HarnessLine(c)

\* ---- the lines the answer settles ----

\* The URL a line prints is the one this command resolved, with any user:password
\* removed. The switch line never carries that userinfo: printing a base URL as
\* the operator typed it would put a password on the terminal, and a Switch URL
\* may carry one, because a base URL is only checked for scheme, host, port,
\* query and fragment.
UrlAtom == IF RawURL /\ urlUser THEN {"url", "userinfo"} ELSE {"url"}

SwitchLine ==
  CASE ~Resolved -> L("na", {})
    [] answer = "noswitch" -> L("fail", {"profile"})
    [] answer = "otherurl" -> L("fail", UrlAtom \cup {"url2"})
    [] answer = "badurl" -> L("fail", UrlAtom)
    [] req = "timeout" -> L("fail", UrlAtom)
    [] answer \in {"error", "refused"} -> L("fail", UrlAtom \cup {"status"})
    [] OTHER -> L("ok", UrlAtom \cup {"latency"})

Answered == req = "answered"

TenantLine ==
  CASE ~Answered -> L("na", {})
    [] answer = "ok" -> L("ok", {"count"})
    [] answer = "okempty" -> L("warn", {"count"})
    [] answer = "notfound" -> L("warn", {"status"})
    [] answer = "unauth" /\ (sent /= "none" \/ BlameStaleCache) -> L("fail", {"status", "source"})
    [] OTHER -> L("na", {})

DefaultLine ==
  CASE ~Resolved \/ dflt = "none" -> L("na", {})
    [] Answered /\ answer = "ok" /\ dflt = "listed" -> L("ok", {"model"})
    [] Answered /\ answer \in {"ok", "okempty"} -> L("warn", {"model"})
    [] OTHER -> L("na", {"model"})

RemoteVerdict(c) ==
  CASE c = "switch" -> SwitchLine
    [] c = "tenant" -> TenantLine
    [] OTHER -> DefaultLine

\* ---- the run ----

Init ==
  /\ cfg \in CfgDom
  /\ prof \in ProfDom
  /\ prof = "named" => cfg = "ok"
  /\ key \in KeyDom
  /\ prof = "named" => key \in NamedKeys
  /\ prof /= "named" => key \in DefaultKeys
  /\ cfg /= "ok" => key \notin {"config", "unresolvable"}
  /\ devKey \in DevDom
  /\ cache \in CacheDom
  /\ deadline \in DeadlineDom
  \* a cache and a deadline exist only beside the default profile's device key
  /\ ~devKey => cache = "none"
  /\ cache = "none" => deadline = "none"
  \* a named profile has a device key only when its entry says device_login
  /\ prof = "named" /\ key /= "device" => ~devKey
  /\ answer \in AnswerDom
  /\ answer \in {"noswitch", "otherurl"} => prof = "named"
  /\ dflt \in DefaultDom
  /\ cfg /= "ok" => dflt = "none"
  /\ answer = "okempty" => dflt /= "listed"
  /\ hfile \in [Harnesses -> HFileDom]
  /\ \A h \in Harnesses : Writer[h] = "none" => hfile[h] = "absent"
  /\ upd \in UpdDom
  /\ urlUser \in UrlUserDom
  /\ pc = "run"
  /\ line = [c \in Checks |-> Pending]
  /\ credSrc = "unset"
  /\ req = "idle"
  /\ sent = "unsent"
  /\ requests = 0
  /\ written = {}
  /\ exit = 0  \* set by Finish; read only once the run is done

\* The local lines read files and the environment. They never wait for the
\* request, so they settle before it is sent, while it is in flight, or after.
\* With LocalWaitsForSwitch they wait, and a request that failed blanks them.
LocalLines ==
  /\ pc = "run"
  /\ \A c \in Local : line[c] = Pending
  /\ LocalWaitsForSwitch => req \in {"none", "answered", "timeout"}
  /\ LET blank == LocalWaitsForSwitch /\ (req = "timeout" \/ answer \in {"error", "refused"})
     IN line' = [c \in Checks |->
                   IF c \in Local THEN (IF blank THEN L("na", {}) ELSE LocalVerdict(c))
                   ELSE line[c]]
  /\ credSrc' = DoctorSrc
  /\ written' = written
                \cup (IF RunUpdateCheck /\ upd /= "off" THEN {"update-check.json"} ELSE {})
                \cup (IF RepairDrift THEN {h \in Harnesses : hfile[h] \in {"other", "otheruserinfo", "loopback"}} ELSE {})
  /\ UNCHANGED <<machine, pc, req, sent, requests, exit>>

\* The one request: GET /v1/models with the credential a launch would send.
\* It is not sent when the profile cannot resolve or the URL is refused.
Send ==
  /\ pc = "run" /\ req = "idle"
  /\ IF Resolved /\ answer \notin {"badurl", "noswitch", "otherurl"}
     THEN /\ req' = "inflight"
          /\ sent' = DoctorSends
          /\ LET minted == IsDevice /\ cache /= "fresh" /\ RefreshOnStale IN
             /\ requests' = requests + (IF minted THEN 2 ELSE 1)
             /\ written' = written \cup (IF minted THEN {"token.json"} ELSE {})
     ELSE /\ req' = "none" /\ sent' = "none"
          /\ UNCHANGED <<requests, written>>
  /\ UNCHANGED <<machine, pc, line, credSrc, exit>>

Answer ==
  /\ req = "inflight" /\ answer /= "hang"
  /\ req' = "answered"
  /\ UNCHANGED <<machine, pc, line, credSrc, sent, requests, written, exit>>

\* The request's deadline passes. Any request may run out, a slow answer too.
Timeout ==
  /\ req = "inflight" /\ ~NoTimeout
  /\ req' = "timeout"
  /\ UNCHANGED <<machine, pc, line, credSrc, sent, requests, written, exit>>

RemoteLines ==
  /\ pc = "run"
  /\ req \in {"none", "answered", "timeout"}
  /\ \A c \in Remote : line[c] = Pending
  /\ line' = [c \in Checks |-> IF c \in Remote THEN RemoteVerdict(c) ELSE line[c]]
  /\ UNCHANGED <<machine, pc, credSrc, req, sent, requests, written, exit>>

Fails == {c \in Checks : line[c].st = "fail"}
Warns == {c \in Checks : line[c].st = "warn"}

\* 3: the profile the operator named does not exist, so no check runs. 0: every
\* line ok or not applicable. 1: a warning and no failure. 2: a failure.
ExitOf == IF UsageError THEN 3 ELSE IF Fails /= {} THEN 2 ELSE IF Warns /= {} THEN 1 ELSE 0

Finish ==
  /\ pc = "run"
  /\ \A c \in Checks : line[c] /= Pending
  /\ pc' = "done"
  /\ exit' = IF WarnExitsZero /\ Fails = {} THEN 0 ELSE ExitOf
  /\ UNCHANGED <<machine, line, credSrc, req, sent, requests, written>>

Next == LocalLines \/ Send \/ Answer \/ Timeout \/ RemoteLines \/ Finish

Spec == Init /\ [][Next]_vars /\ WF_vars(Next)

\* ---- invariants ----

\* The command sends at most one request to the Switch.
OneRequest == requests <= 1

\* The command writes nothing: no config, no token cache, no update cache, no
\* harness file.
NoWrite == written = {}

\* No line prints a switch key, a device token, a device key or a password a
\* URL carries.
NoSecretInLine == \A c \in Checks : line[c].carries \cap Secrets = {}

\* The request carries the credential a launch would send, or nothing; it
\* goes without one only for a device login whose cached token is not fresh.
RequestSendsLaunchCredential ==
  req \in {"inflight", "answered", "timeout"} =>
    /\ sent \in {LaunchSends, "none"}
    /\ (sent = "none" /\ LaunchSends /= "none") => (IsDevice /\ cache /= "fresh")

\* The credential line names the source a launch of this profile reads.
CredentialNamesLaunchSource == credSrc /= "unset" => credSrc = TrueSrc

\* A local line says what the files and the environment say, whatever the
\* Switch does.
LocalLinesIgnoreSwitch ==
  \A c \in Local : line[c] /= Pending => line[c] = LocalVerdict(c)

\* A harness whose launch writes no config is never reported as pointing
\* anywhere. A line reads ok only for a file that names this Switch, and a
\* file that names another Switch or a relay never reads ok.
HonestHarnessLine ==
  \A h \in Harnesses :
    /\ Writer[h] = "none" => line[h].st \in {"pending", "na"}
    /\ line[h].st = "ok" => hfile[h] = "this"
    /\ (Resolved /\ hfile[h] \in {"other", "otheruserinfo", "loopback"}) =>
         line[h].st \in {"pending", "warn"}

\* A warning or a failure says what it saw and what it expected.
FailSaysSawAndExpected ==
  \A c \in Checks : line[c].st \in {"warn", "fail"} => (line[c].saw /\ line[c].exp)

\* The exit status is a function of the line states, and a name the file does
\* not hold is exit 3 whatever the lines say.
ExitFollowsChecks == pc = "done" => exit = ExitOf

\* A device login whose cached token is not fresh is never blamed for a 401
\* the command caused by sending nothing.
NoMintNoBlame ==
  (IsDevice /\ cache /= "fresh" /\ sent = "none") => line["tenant"].st /= "fail"

\* ---- property ----

\* Every run ends, a Switch that never answers included.
Finishes == <>(pc = "done")

TypeOK ==
  /\ pc \in {"run", "done"}
  /\ \A c \in Checks : line[c].st \in States
  /\ req \in {"idle", "none", "inflight", "answered", "timeout"}
  /\ sent \in {"unsent", "none", "key", "token"}
====
