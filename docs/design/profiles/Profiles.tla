---- MODULE Profiles ----
\* Launcher profiles in ~/.prizmal/config.json: which profile a prizmal process
\* acts for, which credential it sends, and what each write to the file changes.
\* Written with the design in ../profiles.md, before any of it is implemented.
\*
\* The file's top-level members are the profile named "default", the file an
\* older CLI reads and writes. Every other profile lives under `profiles`, and
\* `active_profile` names the one a bare command uses. A named profile holds one
\* credential kind: a stored switch key, a device login, or a key it reads from
\* one environment variable and nowhere else ("envonly"). The default profile
\* may hold a key and a device login together, because today's file may.
\*
\* Each mutation constant, set TRUE, is an implementation the design rejects.
\* A configuration that sets one shows which invariant the rejection protects.
EXTENDS Naturals

CONSTANTS
  Named,               \* the names under `profiles`, such as {"s"}
  Procs,               \* prizmal processes that run at the same time
  CmdAlphabet,         \* the commands a process may run, a subset of Cmds
  InitOld,             \* start every run from one empty file an older CLI wrote
  UnlockedWrites,      \* a write loads the file, then saves it later, with no lock between
  PersistSelection,    \* a launch saves the profile it used as active_profile
  HelperFollowsActive, \* a session's credential helper selects a profile again instead of reading its pin
  EnvOnlyFallsBack,    \* an env-only profile whose variable is unset uses $PRIZMAL_SWITCH_KEY
  NamedReadsSwitchKey, \* $PRIZMAL_SWITCH_KEY outranks a named profile's stored key, as it outranks the default's
  SharedDeviceDir,     \* every profile keeps its device key and token in ~/.prizmal itself
  DanglingActive,      \* `profile remove` removes the active profile and leaves active_profile naming it
  OldCliDropsUnknown   \* an older CLI, before it kept unknown members, saves the file

Prof == {"default"} \cup Named
Unset == "unset"
Cmds == {"launch", "launchkey", "login", "pick", "oldpick", "use", "remove"}
Writes == {"login", "pick", "oldpick", "use", "remove"}
Kinds == {"absent", "none", "key", "device", "both", "envonly"}
DeviceKinds == {"device", "both"}
KeyKinds == {"key", "both"}
\* A credential is tagged with where it came from: a profile's own name, the
\* --api-key flag, or the ambient $PRIZMAL_SWITCH_KEY.
Tags == Prof \cup {"flag", "ambient", "none"}
Members == {<<"file", "active">>} \cup {<<p, "kind">> : p \in Prof}
                              \cup {<<p, "stored">> : p \in Prof}
                              \cup {<<p, "model">> : p \in Prof}

VARIABLES
  \* ~/.prizmal/config.json and the device files beside it
  kind,       \* [Prof -> Kinds]: what each profile holds
  stored,     \* [Prof -> SUBSET Tags]: the tag of the credential each profile keeps
  model,      \* [Prof -> 0..1]: default_model, 1 once a pick saved one
  active,     \* active_profile, or Unset
  expired,    \* [Prof -> BOOLEAN]: the profile's device sign-in has passed its deadline
  \* the operator's shell
  envProfile, \* $PRIZMAL_PROFILE, or Unset
  ambient,    \* $PRIZMAL_SWITCH_KEY is set
  envVar,     \* [Prof -> BOOLEAN]: the variable an env-only profile names is set
  \* each process
  pc,         \* "idle", "selected", "reading", "running", "done", "refused"
  cmd,        \* the command: "launch", "launchkey", "login", "pick", "oldpick", "use", "remove"
  arg,        \* the profile `use` or `remove` names
  sel,        \* the profile the process acts for
  selKind,    \* that profile's kind when the launch resolved it
  src,        \* where the launch's credential came from: "device", "stored", "var", "flag", "ambient", "none", "refuse"
  helperProf, \* the profile the session's credential helper last resolved, or Unset
  helperUsed, \* the tag of the credential the helper last printed, "none" when it printed nothing
  snap,       \* the file as an unlocked write loaded it
  \* ghosts
  file0,      \* the file before anything ran
  expected,   \* the file every committed write leads to, applied at once
  intended,   \* members some command was asked to change
  lastLogin   \* the profile the last login wrote, and the members it changed

fileVars == <<kind, stored, model, active>>
procVars == <<pc, cmd, arg, sel, selKind, src, helperProf, helperUsed, snap>>
vars == <<fileVars, expired, envProfile, ambient, envVar, procVars, file0, expected, intended, lastLogin>>

File == [kind |-> kind, stored |-> stored, model |-> model, active |-> active]
Get(f, m) == IF m[1] = "file" THEN f.active ELSE f[m[2]][m[1]]
Changed(f, g) == {m \in Members : Get(f, m) /= Get(g, m)}
Exists(f, p) == f.kind[p] /= "absent"

\* The tag of the credential a profile keeps, for the one credential kind a
\* named profile holds. The default profile may hold a key and a device login.
Own(k, p) == IF k \in {"key", "device", "both"} THEN {p} ELSE {}

\* The file an older CLI leaves on a machine that never configured anything.
EmptyOld == [kind |-> [p \in Prof |-> IF p = "default" THEN "none" ELSE "absent"],
             stored |-> [p \in Prof |-> {}],
             model |-> [p \in Prof |-> 0],
             active |-> Unset]

FileInit ==
  \/ /\ InitOld
     /\ kind = EmptyOld.kind /\ stored = EmptyOld.stored
     /\ model = EmptyOld.model /\ active = EmptyOld.active
  \/ /\ ~InitOld
     /\ kind \in {k \in [Prof -> Kinds] :
                    /\ k["default"] \in {"none", "key", "device", "both"}
                    /\ \A p \in Named : k[p] \in {"absent", "key", "device", "envonly"}}
     /\ stored = [p \in Prof |-> Own(kind[p], p)]
     /\ model \in [Prof -> 0..1]
     /\ active \in {Unset} \cup {p \in Named : kind[p] /= "absent"}

Init ==
  /\ FileInit
  /\ expired = [p \in Prof |-> FALSE]
  /\ envProfile \in {Unset} \cup Prof
  /\ ambient \in BOOLEAN
  /\ envVar \in [Prof -> BOOLEAN]
  /\ pc = [i \in Procs |-> "idle"]
  /\ cmd = [i \in Procs |-> "launch"]
  /\ arg = [i \in Procs |-> "default"]
  /\ sel = [i \in Procs |-> "default"]
  /\ selKind = [i \in Procs |-> "none"]
  /\ src = [i \in Procs |-> "none"]
  /\ helperProf = [i \in Procs |-> Unset]
  /\ helperUsed = [i \in Procs |-> "none"]
  /\ snap = [i \in Procs |-> File]
  /\ file0 = File
  /\ expected = File
  /\ intended = {}
  /\ lastLogin = [prof |-> Unset, changed |-> {}]

\* --profile, then $PRIZMAL_PROFILE, then active_profile, then "default".
Select(flag, f) ==
  IF flag /= Unset THEN flag
  ELSE IF envProfile /= Unset THEN envProfile
  ELSE IF f.active /= Unset THEN f.active
  ELSE "default"

\* A login gives the selected profile a device login (a key and a token tagged
\* with its own name). With SharedDeviceDir the files are the same for every
\* profile, so every profile that holds a device login now holds the new one.
LoginKind(k) == IF k = "key" THEN "both" ELSE IF k \in {"absent", "none"} THEN "device" ELSE k
Apply(i, f) ==
  CASE cmd[i] = "login" ->
         LET k2 == [f.kind EXCEPT ![sel[i]] = LoginKind(f.kind[sel[i]])]
             s1 == [f.stored EXCEPT ![sel[i]] = {sel[i]}]
             s2 == IF SharedDeviceDir
                   THEN [p \in Prof |->
                           IF k2[p] \in DeviceKinds
                           THEN {sel[i]} \cup (IF k2[p] = "both" /\ p /= sel[i] THEN {p} ELSE {})
                           ELSE s1[p]]
                   ELSE s1
         IN [f EXCEPT !.kind = k2, !.stored = s2]
    [] cmd[i] = "pick" -> [f EXCEPT !.model[sel[i]] = 1]
    [] cmd[i] = "oldpick" ->
         IF OldCliDropsUnknown
         THEN [f EXCEPT !.model["default"] = 1,
                        !.kind = [p \in Prof |-> IF p = "default" THEN f.kind[p] ELSE "absent"],
                        !.stored = [p \in Prof |-> IF p = "default" THEN f.stored[p] ELSE {}],
                        !.active = Unset]
         ELSE [f EXCEPT !.model["default"] = 1]
    [] cmd[i] = "use" -> [f EXCEPT !.active = arg[i]]
    [] cmd[i] = "remove" ->
         [f EXCEPT !.kind[arg[i]] = "absent", !.stored[arg[i]] = {}, !.model[arg[i]] = 0]
    [] OTHER -> f

\* The members each command is asked to change.
Asked(i) ==
  CASE cmd[i] = "login" -> {<<sel[i], "kind">>, <<sel[i], "stored">>}
    [] cmd[i] = "pick" -> {<<sel[i], "model">>}
    [] cmd[i] = "oldpick" -> {<<"default", "model">>}
    [] cmd[i] = "use" -> {<<"file", "active">>}
    [] cmd[i] = "remove" -> {<<arg[i], "kind">>, <<arg[i], "stored">>, <<arg[i], "model">>}
    [] OTHER -> {}

\* Whether the command may run against the file it reads. A login refuses a
\* profile that holds a switch key or reads one from the environment: a named
\* profile holds one credential kind. `pick` names an existing profile. `use`
\* names an existing profile, and `remove` an existing named profile that is not
\* active, so active_profile changes only through `use`.
Allowed(i, f) ==
  CASE cmd[i] = "login" ->
         \/ sel[i] = "default"
         \/ f.kind[sel[i]] \in {"absent", "device"}
    [] cmd[i] = "pick" -> Exists(f, sel[i])
    [] cmd[i] = "use" -> Exists(f, arg[i])
    [] cmd[i] = "remove" ->
         /\ arg[i] /= "default"
         /\ Exists(f, arg[i])
         /\ (DanglingActive \/ f.active /= arg[i])
    [] OTHER -> TRUE

SetFile(g) == kind' = g.kind /\ stored' = g.stored /\ model' = g.model /\ active' = g.active

\* A process starts: it reads the command line and selects a profile.
Start(i) ==
  /\ pc[i] = "idle"
  /\ \E c \in CmdAlphabet \cap {"launch", "launchkey", "login", "pick", "oldpick"}, flag \in {Unset} \cup Prof :
       /\ cmd' = [cmd EXCEPT ![i] = c]
       /\ arg' = [arg EXCEPT ![i] = "default"]
       /\ sel' = [sel EXCEPT ![i] = IF c = "oldpick" THEN "default" ELSE Select(flag, File)]
       /\ pc' = [pc EXCEPT ![i] = "selected"]
  /\ UNCHANGED <<fileVars, expired, envProfile, ambient, envVar, selKind, src, helperProf, helperUsed, snap,
                 file0, expected, intended, lastLogin>>

\* `profile use NAME` and `profile remove NAME` name the profile they change
\* instead of selecting one.
StartTarget(i) ==
  /\ pc[i] = "idle"
  /\ \E c \in CmdAlphabet \cap {"use", "remove"}, p \in Prof :
       /\ cmd' = [cmd EXCEPT ![i] = c]
       /\ arg' = [arg EXCEPT ![i] = p]
       /\ sel' = [sel EXCEPT ![i] = "default"]
       /\ pc' = [pc EXCEPT ![i] = "selected"]
  /\ UNCHANGED <<fileVars, expired, envProfile, ambient, envVar, selKind, src, helperProf, helperUsed, snap,
                 file0, expected, intended, lastLogin>>

\* The tag of the credential a source sends.
Tag(p, s) == IF s \in {"stored", "device", "var"} THEN p ELSE s

\* The credential a profile resolves. The default profile resolves as today: an
\* explicit --api-key, then a device login whose refresh works, then
\* $PRIZMAL_SWITCH_KEY, then the stored key. A named profile reads its own
\* credential and nothing else; --api-key is refused for it.
CredSource(p, fk) ==
  LET k == kind[p]
      dev == k \in DeviceKinds /\ ~expired[p] /\ stored[p] /= {}
  IN IF p = "default" THEN
       IF fk THEN "flag"
       ELSE IF dev THEN "device"
       ELSE IF ambient THEN "ambient"
       ELSE IF k \in KeyKinds THEN "stored"
       ELSE "none"
     ELSE IF k = "absent" THEN "refuse"
     ELSE IF fk THEN "refuse"
     ELSE IF k = "envonly" THEN
       IF envVar[p] THEN "var"
       ELSE IF EnvOnlyFallsBack /\ ambient THEN "ambient"
       ELSE "refuse"
     ELSE IF k = "key" THEN
       IF NamedReadsSwitchKey /\ ambient THEN "ambient" ELSE "stored"
     ELSE IF k = "device" THEN
       IF dev THEN "device" ELSE "refuse"
     ELSE "refuse"

\* A launch: it resolves the credential, pins the profile for the session's
\* helper (PRIZMAL_PROFILE in the harness's environment), and starts the
\* harness. With PersistSelection it also saves the profile as active_profile,
\* which no operator asked for.
Launch(i) ==
  /\ pc[i] = "selected" /\ cmd[i] \in {"launch", "launchkey"}
  /\ LET s == CredSource(sel[i], cmd[i] = "launchkey") IN
     /\ pc' = [pc EXCEPT ![i] = IF s = "refuse" THEN "refused" ELSE "running"]
     /\ src' = [src EXCEPT ![i] = s]
     /\ selKind' = [selKind EXCEPT ![i] = kind[sel[i]]]
     /\ IF PersistSelection /\ s /= "refuse"
        THEN /\ active' = sel[i]
             /\ UNCHANGED <<kind, stored, model>>
        ELSE UNCHANGED fileVars
  /\ UNCHANGED <<expired, envProfile, ambient, envVar, cmd, arg, sel, helperProf, helperUsed, snap,
                 file0, expected, intended, lastLogin>>

\* The harness runs `prizmal auth token`, a fresh process, for each device
\* token. It reads the profile its launch pinned, or with HelperFollowsActive
\* it selects a profile again from the file and the environment it inherited.
\* A named profile's helper fails closed; the default profile's falls back to a
\* switch key after the sign-in deadline, as today.
Helper(i) ==
  /\ pc[i] = "running" /\ src[i] = "device"
  /\ LET hp == IF HelperFollowsActive THEN Select(Unset, File) ELSE sel[i]
         s == CredSource(hp, FALSE)
     IN /\ helperProf' = [helperProf EXCEPT ![i] = hp]
        /\ helperUsed' = [helperUsed EXCEPT ![i] = IF s = "refuse" THEN "none" ELSE Tag(hp, s)]
  /\ UNCHANGED <<fileVars, expired, envProfile, ambient, envVar, pc, cmd, arg, sel, selKind, src, snap,
                 file0, expected, intended, lastLogin>>

Commit(i, from) ==
  LET g == Apply(i, from) IN
  /\ SetFile(g)
  /\ expected' = Apply(i, expected)
  /\ intended' = intended \cup Asked(i)
  /\ lastLogin' = IF cmd[i] = "login" THEN [prof |-> sel[i], changed |-> Changed(File, g)] ELSE lastLogin
  /\ expired' = IF cmd[i] = "login" THEN [expired EXCEPT ![sel[i]] = FALSE] ELSE expired
  /\ pc' = [pc EXCEPT ![i] = "done"]

\* A write under the config lock: read, change one member, rename into place.
WriteLocked(i) ==
  /\ ~UnlockedWrites
  /\ pc[i] = "selected" /\ cmd[i] \in Writes
  /\ IF Allowed(i, File) THEN Commit(i, File)
     ELSE /\ pc' = [pc EXCEPT ![i] = "refused"]
          /\ UNCHANGED <<fileVars, expected, intended, lastLogin, expired>>
  /\ UNCHANGED <<envProfile, ambient, envVar, cmd, arg, sel, selKind, src, helperProf, helperUsed, snap, file0>>

\* The same write in two steps, as today's Load then Save: another process can
\* save between them.
WriteRead(i) ==
  /\ UnlockedWrites
  /\ pc[i] = "selected" /\ cmd[i] \in Writes
  /\ snap' = [snap EXCEPT ![i] = File]
  /\ pc' = [pc EXCEPT ![i] = IF Allowed(i, File) THEN "reading" ELSE "refused"]
  /\ UNCHANGED <<fileVars, expired, envProfile, ambient, envVar, cmd, arg, sel, selKind, src, helperProf,
                 helperUsed, file0, expected, intended, lastLogin>>

WriteSave(i) ==
  /\ pc[i] = "reading"
  /\ Commit(i, snap[i])
  /\ UNCHANGED <<envProfile, ambient, envVar, cmd, arg, sel, selKind, src, helperProf, helperUsed, snap, file0>>

\* A device sign-in passes its deadline.
Expire(p) ==
  /\ kind[p] \in DeviceKinds /\ ~expired[p]
  /\ expired' = [expired EXCEPT ![p] = TRUE]
  /\ UNCHANGED <<fileVars, envProfile, ambient, envVar, procVars, file0, expected, intended, lastLogin>>

Next ==
  \/ \E i \in Procs : Start(i) \/ StartTarget(i) \/ Launch(i) \/ Helper(i)
                      \/ WriteLocked(i) \/ WriteRead(i) \/ WriteSave(i)
  \/ \E p \in Prof : Expire(p)

Spec == Init /\ [][Next]_vars

\* ---- invariants ----

\* What each profile may send: its own credential, and for the default profile
\* the two sources today's precedence reads, --api-key and $PRIZMAL_SWITCH_KEY.
Permitted(p) == IF p = "default" THEN {"default", "flag", "ambient", "none"} ELSE {p, "none"}

\* A launch of an env-only profile sends the key from its own variable, and
\* nothing when that variable is unset.
EnvOnlyFromVar ==
  \A i \in Procs : (pc[i] = "running" /\ selKind[i] = "envonly") => (src[i] = "var" /\ Tag(sel[i], src[i]) = sel[i])

\* The file names at most one active profile, and that profile exists. Every
\* running session acts for one profile: its helper resolves the profile its
\* launch resolved.
ExactlyOneActive ==
  /\ (active /= Unset) => Exists(File, active)
  /\ \A i \in Procs : helperProf[i] \in {Unset, sel[i]}

\* An old file (no `profiles`, no `active_profile`) keeps every member that no
\* operator command asked to change. Reading it, launching from it, and
\* refreshing a token change nothing in it.
IsOld(f) == f.active = Unset /\ \A p \in Named : f.kind[p] = "absent"
OldFileRoundTrips ==
  IsOld(file0) => \A m \in Members \ intended : Get(File, m) = Get(file0, m)

\* No save deletes or rewrites a member the command was not asked to change:
\* the rule an older CLI that does not model `profiles` must also keep.
UnaskedMembersKept == \A m \in Members \ intended : Get(File, m) = Get(file0, m)

\* A login changes the credential of the profile it selected, and no other
\* member of the file.
LoginWritesOnlySelected ==
  lastLogin.changed \subseteq {<<lastLogin.prof, "kind">>, <<lastLogin.prof, "stored">>}

\* Each profile keeps only its own credential, and every credential a launch
\* or a helper sends belongs to the profile the launch selected.
NoCredentialCrossing ==
  /\ \A p \in Prof : stored[p] \subseteq {p}
  /\ \A i \in Procs : pc[i] = "running" => Tag(sel[i], src[i]) \in Permitted(sel[i])
  /\ \A i \in Procs : helperUsed[i] \in Permitted(sel[i])

\* No committed write is lost: the file is what applying each write's change,
\* one at a time, leads to.
NoLostWrite == File = expected

TypeOK ==
  /\ kind \in [Prof -> Kinds] /\ model \in [Prof -> 0..1]
  /\ active \in {Unset} \cup Prof
  /\ pc \in [Procs -> {"idle", "selected", "reading", "running", "done", "refused"}]
====
