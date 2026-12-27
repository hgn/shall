# Shall: requirements for a world where AI does the building

> **Status: design draft.** This explains the ideas. What exactly has to hold is written only in the
> [requirements](https://github.com/hgn/shall-requirements), which are managed with `shall`. The
> `shall` tool in this repository is a pilot.

When AI writes most of the code, and languages like [Rattle](https://github.com/anthropics/rattle)
can prove that code meets its specification, one question is left: does the specification say what
was meant? Requirements become the most valuable artifact of a project, yet today they live in
documents and tools that were built for human readers and manual upkeep.

**Shall** is an open standard for storing, versioning and connecting requirements. `shall` is its
command line tool.

An AI agent does not need a big application with everything built in. It needs small tools that do
exactly one thing, have a precise interface and always give the same answer. That is the Unix
philosophy, and it fits agents even better than it fits people. Shall is such a tool for
requirements.

## Principles

1. **Small, exact core.** Only what is needed to connect and trace requirements across independent
   systems is fixed. Everything else is left to the project.
2. **One job.** Shall knows requirements, the relations between them and the terms they use. Tests,
   code and tickets belong to other tools. They point to requirements, never the other way.
   Whether a requirement is implemented or tested is therefore not recorded here, and neither is the
   address of a system that knows.
3. **Deterministic.** The same repository state always gives the same result, without a model.
4. **No silent rot.** When a requirement changes, `shall` names the requirements that build on it,
   and other systems can ask whether what they rely on is still current.
5. **Traceable.** Every change to a requirement, whether content, field or link, records who made
   it, which agent was involved, and why.
6. **AI first.** Agents are the main users. Every command has an exact JSON interface, says what it
   left out, and never asks an agent a question. People get readable text from the same commands.
7. **Open.** Not tied to a vendor or a model, and usable from a weekend project up to a system of
   many products.

## A requirement

Each requirement is a directory. The current state, the log and each superseded version have their
own files:

```
requirements/
  kzst.../
    requirement.toml      current content, fields and links
    log.toml              every change, only ever extended
    versions/
      70c1....toml        superseded content, never changed
    attachments/
      5d1e...             attached files such as pictures, never changed
```

Files always hold IDs and hashes in full, as in the following `requirement.toml`. Most other
examples shorten them.

```toml
id = "kzstpwhynjxqvgry"
status = "active"
group = ["gui", "left"]
labels = ["llr"]
rationale = "Tests with 80 ms and 60 ms showed that users notice the delay."
x-team = "network"

[content]
text = "The service responds within 50 ms."
formal = "G (request -> F[0,50ms] response)"
formal-language = "mtl"

[[link]]
type = "refines"
target = "vjhgqzmxryknwsth"
```

Next to it, `log.toml` holds the history: how the requirement got into this state.

```toml
[[entry]]
id = "501bf66616da1118d2f4b50375a8e5a63a8d19b8d66d0123fd0cdaf2190badc8"
prev = []
version = "70c1ca606f4b6b5500852dd788d151c7af49a6b98a7fd90e600c0980e2b01c5d"
date = 2026-12-25T18:00:00Z
author = "Hagen <hagen@example.org>"
message = "Initial version, 100 ms."
link-add = [
    "refines vjhgqzmxryknwsth",
]

[entry.set]
status = "draft"
group = ["gui", "left"]
labels = ["llr"]
rationale = ""
x-team = "network"

[[entry]]
id = "45ea79e14276bb52e0f7be9df051e601ea0e26790d12b3dd2326c677a0a4fd5a"
prev = [
    "501bf66616da1118d2f4b50375a8e5a63a8d19b8d66d0123fd0cdaf2190badc8",
]
version = "0d6ee7369bd088f0ee6f912a19a6a4c5d36c1c381e91f38656a19c233dbbabb9"
date = 2027-01-14T10:30:00Z
author = "Hagen <hagen@example.org>"
agent = "claude-code"
message = "User tests: input feels sluggish above 60 ms."

[[entry]]
id = "30aebdf0f427d930e9ef70e748f84f6f3c3561fb6184db63a334b2a865bf8df5"
prev = [
    "45ea79e14276bb52e0f7be9df051e601ea0e26790d12b3dd2326c677a0a4fd5a",
]
version = "0d6ee7369bd088f0ee6f912a19a6a4c5d36c1c381e91f38656a19c233dbbabb9"
date = 2027-01-15T19:00:00Z
author = "Hagen <hagen@example.org>"
message = "Reviewed against the user tests."

[entry.set]
status = "active"
rationale = "Tests with 80 ms and 60 ms showed that users notice the delay."
```

- **`[[entry]]`** is one change, the oldest first. Each entry records when it was made, by whom and
  why (`message`), and which version of the content was valid afterwards. The double brackets are
  TOML for "one more item of a list".
- **`[entry.set]`** belongs to the entry above it and holds the fields that this change set, with
  their new values. The last entry of the example sets the status to `active` and adds a
  `rationale`. An entry without it, like the second one, only changed the content or links.

Nobody writes the log by hand. `shall` appends an entry with every change.

### Identity and version

- The **ID** consists of 16 random letters. It never changes and says nothing about the requirement.
  The letters `ghjkmnpqrstvwxyz` do not occur in a hash, so even a shortened ID is never mistaken
  for a commit, a snapshot or a version.
- The **version** is the SHA-256 hash of everything in `[content]`, and of nothing else. Identical
  content is the identical version. Restoring old content restores its old version.
- The **anchor** `<id>:<version>` names exactly one state of one requirement. This is what other
  systems use. The bare ID means the current state, and this is what links use.

The hash is computed from the values, not from the bytes of the file, so formatting and field order
do not matter. IDs and hashes may be shortened for input and output, as in `kzst:0d6e`. If a short
form is ambiguous, `shall` stops with an error and never guesses.

### Content

`text` states the requirement in prose. `formal` and `formal-language` optionally add a formal
statement in any language, and only appear together. Both must say the same thing. If they do not,
the requirement is faulty and neither side wins automatically.

### Attachments

A requirement can be enriched with any number of files, for example a picture of how a user
interface should look:

```toml
[[content.attachment]]
name = "mockup"
type = "image/png"
hash = "5d1e..."
description = "Status line at the top, temperature in large type in the middle."
```

- **The section decides about the meaning.** In `[content]` an attachment is binding and part of the
  version. Outside, it is an illustration, and replacing it leaves tests and evidence valid.
- **The file is stored next to the requirement**, unchanged and under its hash. That keeps the TOML
  file readable, and new versions do not copy the picture.
- **The description is required.** It says what counts in the picture, and makes the requirement
  readable for models that cannot see images.
- **`shall show` lists attachments but does not output them**, since a picture costs an agent a lot
  of context. Whoever needs it asks for it: `shall show kzst --attachment mockup > mockup.png`.

### Fields

- **Standard fields** such as `status` have exactly defined values. `shall` writes each of them
  explicitly when it creates a requirement, so nothing depends on a hidden default.
- **Custom fields** start with `x-`. A repository declares its custom fields once, with a type and a
  default value. The standard itself never uses the prefix. A field that is no longer needed is
  retired, so that old log entries stay valid.
- **The section decides about the hash.** A custom field inside `[content]` is part of the version,
  a field anywhere else is not.

`status` has four values:

| Value | Meaning |
|---|---|
| `draft` | Being worked on, not binding yet |
| `active` | In force, this is what counts |
| `rejected` | Considered and turned down, kept together with the reason |
| `retired` | Was in force once, no longer is |

The status does not change by itself. When the content of an `active` requirement changes, it stays
`active` in its new version. The new version is the signal for other systems: whatever they recorded
for the old anchor does not cover the new one.

`group` gives a requirement its one place in a hierarchy of any depth. It is optional, an empty list
means no group.

- The file stores the path as a list, `["gui", "left"]`. On the command line the same path is
  written with colons, `gui:left`.
- Names are lowercase and must not contain a colon.
- A requirement in `gui:left` also belongs to `gui`.

`labels` say what kind of requirement it is, for example `hlr` and `llr` for high-level and
low-level requirements, or `adr` for an architecture decision. A requirement can have any number of
labels or none. They are lowercase and have no hierarchy.

For groups and labels alike:

- They are declared once in the repository before they are used, and `shall` rejects unknown ones.
  A typo therefore cannot create a new group unnoticed.
- They are outside `[content]`. Changing them creates a log entry but no new version, so tests and
  evidence stay valid.
- They only sort. Which high-level requirement a low-level one belongs to is stated by a `refines`
  link.

`rationale` optionally explains at length why the requirement exists: background, constraints and
alternatives that were turned down. It is outside `[content]` as well, because a better explanation
does not change what is required. The `message` of a log entry, in contrast, says why one particular
change was made.

An architecture decision record (ADR) is a requirement with the label `adr`: `text` holds the
decision, `rationale` the context and the rejected alternatives. Requirements that follow
from it link to it, and a later decision that takes its place uses `replaces`.

Standard and custom fields can be queried with
[CEL](https://github.com/google/cel-spec), the Common Expression Language:

```sh
shall list --filter 'req.status == "active" && req["x-team"] != "network"'
```

`shall list --group gui --labels llr` is the short way for groups and labels. A group includes
everything below it.

### Relations

| Type | Meaning |
|---|---|
| `refines` | Makes a higher-level requirement more concrete. Gives any number of levels. |
| `depends-on` | Only makes sense as long as the other requirement holds. |
| `replaces` | Takes the place of a requirement that has ended. |

- A link is stored only where it starts. `shall` computes the opposite direction.
- A requirement can refine several others, but relations never form a cycle.
- A link points to a requirement, never to a version of it. Whoever needs a fixed state takes a
  snapshot of the whole repository.

### History

The log is part of the requirement. **Every change gets an entry**: content, standard and custom
fields, and links. One step makes one entry, even if it changes several things.

- `version` is the content version after the change. It stays the same if only fields or links
  changed.
- `set` holds the new values of changed fields. `link-add` and `link-remove` list changed links.
- `message` says why the change was made. What changed is already in the entry.
- `prev` names the preceding entries. A merge has two.
- `id` is the SHA-256 hash of the entry including `prev`, so a later change to an old entry is
  detected. This protects against accidents. Whoever recomputes all hashes on purpose is found by
  `shall check --history`, see below.

Replaying the log gives exactly the current fields, links and version. `shall check` uses this to
find changes that bypassed the log.

```
*    e5  0d6e  50 ms   Hagen        merge: 50 ms, measurements rule out 80 ms
|\
| *  e4  88aa  80 ms   claude-code  target hardware does not reach 50 ms
* |  e3  0d6e  50 ms   Hagen        status: active
* |  e2  0d6e  50 ms   claude-code  input feels sluggish above 60 ms
|/
*    e1  70c1  100 ms  Hagen        initial version
```

The log and `versions/` hold the complete history of a requirement in a single checkout. It does not
depend on the Git history, and it survives a squash or a shallow clone.

## The repository

Requirements live in a **dedicated Git repository** with a fixed layout.

- `shall.toml` holds the configuration, such as groups, labels and partners.
- `shall.index` lists every requirement with its latest log entry. A requirement that was deleted,
  or a log that was cut off, is noticed immediately.
- `snapshots/` holds frozen states of all requirements, see below.
- `terms/` holds the glossary, see below.
- Every copy can be changed independently, and `shall sync` brings the copies together. Only if two
  copies changed the same requirement or term, someone has to decide, and the decision goes into
  the log.
- A project that uses the requirements records the commit it relies on, in a small file or by
  including the repository as a Git submodule. It moves to a newer state only on purpose.

### Snapshots

A snapshot freezes everything at once: all requirements, their links, the groups, labels and custom
fields, and the state of all partner repositories.

```
$ shall snapshot new --name release-1.0 --description "As delivered"
2026-12-26-4f1c9a2e  release-1.0
$ shall list --snapshot release-1.0
$ shall show kqymwntx --snapshot release-1.0
```

It is a small directory with three files. `refs.txt` lists every requirement with its version and
its latest log entry, `shall.toml` is a copy of the configuration, and `meta.toml` holds name, date,
author, and optionally a description:

```
snapshots/
  2026-12-26-4f1c9a2e/
    meta.toml
    refs.txt
    shall.toml
```

Since old content and logs are never removed, this list is enough to restore the complete state. A
snapshot is never changed, and there can be any number of them.

Comparing with a snapshot shows what has to be looked at, for example before the next release:

```
$ shall diff --since-snapshot release-1.0
changed   qkrznhwj  (content)  The sensor is accurate to 2 °C.
affected  kqymwntx  depends-on qkrznhwj
```

`affected` are requirements that have not changed themselves, but refine a changed one or depend on
it.

### Finding outdated requirements

A requirement changes, but the code and the tests that were made for it do not notice. So whatever
builds on a requirement records its anchor, the ID together with the version, for example in a
comment of the test:

```
// Checks kzstpwhynjxqvgry:70c1ca606f4b...
```

`shall outdated` takes such anchors and returns those that need attention:

```
$ shall outdated kzst:70c1 vjhg:9e4f qqxh:02bc
kzst:70c1  changed  -> 0d6e  "User tests: input feels sluggish above 60 ms."
qqxh:02bc  ended  retired
1 of 3 current, not listed
```

| Result | Meaning | What to do |
|---|---|---|
| `changed` | The content is different now. The reasons come from the log. | Look at code and test again, then record the new anchor |
| `ended` | The requirement was rejected or retired | Decide whether code and test are still needed |
| `unknown` | The requirement or the version does not exist in this state | Correct the anchor |

The new anchor is recorded last, after code and test were looked at. Whoever only replaces the
anchor makes everything look current without having checked anything.

**Which state counts** depends on the question:

| Question | Compare with |
|---|---|
| Does everything match the state we build? | `--snapshot release-1.0`, or `--commit` with the recorded commit |
| Has anything changed since? | `--branch main` |
| Does it match what is checked out? | no option |

**Why the anchor contains the version and not the name of a snapshot.** A project often builds one
particular snapshot. It records that once, for the whole project, and not in every test. The version
only changes if the content of this requirement does. If five of 500 requirements are different in
the next snapshot, exactly their tests are reported. With the name of the snapshot in the anchor,
every test would have to be edited, and nobody would see which five matter.

`shall outdated` only knows the anchors it is given, so it does not report requirements that nothing
has been built for yet. `shall list --snapshot release-1.0` returns all that apply, and the test
system compares them with its anchors. `shall diff` shows everything that changed between two
states, no matter who uses it.

A valid anchor needs attention in exactly two cases: the content has a different version now, or the
requirement is `rejected` or `retired`. A `draft` is fine, since tests may be written before it
becomes `active`. Changes to group, labels, `rationale` or links do not affect it.

- The old anchor stays usable. `shall show kzst:70c1` still shows the content it stands for.
- The reason for the change comes along, which often settles whether a test has to be adapted.
- The exit code tells whether anything was reported. A CI job can fail on a mismatch with the
  recorded commit and only warn about news on `main`.
- At least one anchor is required. Long lists can be read from standard input.
- `shall` receives a list of anchors and nothing else. It does not know what they are used for.

A bare ID always means the current state, so a change goes unnoticed. Evidence should therefore
always refer to an anchor.

### Terms

A project uses words that only its own people understand. If their meaning is written down nowhere,
an AI agent guesses. So the repository has a glossary for terms, abbreviations and keywords:

```
$ shall term add "Left main system" --abbreviation LMS \
    --description "The left one of the two main hydraulic systems of the aircraft." \
    -m "New colleagues keep asking"
$ shall term show LMS
term:         Left main system
abbreviation: LMS
status:       active
modified:     2026-12-27 17:05Z
description:  The left one of the two main hydraulic systems of the aircraft.
```

**A new repository already contains MUST, MUST NOT, SHOULD, SHOULD NOT and MAY.** They only have
their special meaning in capital letters, and each one only counts for the statement it is used in,
since a requirement can contain several. Whoever has to choose between MUST and SHOULD thinks about
how binding a statement really is, and a clear MUST is easier to test. They are ordinary terms: a
project that prefers other words changes or removes them.

- **A term explains, it never requires.** What has to hold is a requirement. "Overheating means that
  the device is too hot for safe operation" is a term, "above 80 °C the device turns off" is not.
  Otherwise a change of a description would silently change every requirement that uses the word.
- **One term, one meaning.** Upper and lower case make no difference, and an abbreviation belongs to
  a single term. `shall term show LMS` finds the entry too.
- **The glossary only grows.** `shall term remove` marks an entry as removed. It stays in the file
  together with its log, so older texts can still be understood. Terms are not part of snapshots.
- **Short on purpose.** A term has at most 128 characters, a description at most 512, plain text in
  one line.
- **Agents are told.** `shall prime` says how many terms there are and how to read them. An agent
  proposes a missing term, a person decides.

`shall` does not look for terms in requirements. A search would miss "systems" when the term is
"system", and an answer that is only right most of the time is worse than none.

### Federation

Several requirements repositories can be connected, for example to build a system out of products.
Each repository lists its partners once in its configuration:

```toml
[[remote]]
name = "router"
url = "https://git.example.org/router-req.git"
commit = "a91f..."
```

- Requirements of a partner are read-only.
- The terms of a partner are visible and marked with its name. Its requirements are read with its
  terms, since the same word can have a different meaning there.
- Products do not know the systems they are used in. The system adds its own requirement that
  `refines` the system goal and `depends-on` the requirement of the product.
- If partners rely on different versions of the same requirement, `shall` reports it and does not
  try to resolve it.

## The tool

People and agents read and write requirements only through `shall`, neither through the files nor
through Git. This keeps the context of agents small and the data consistent. It is not access
control: confidential requirements belong in a separate repository.

The commands below are all that is needed in daily work. Since only `shall` operates the Git
repository, it knows what happened there and can handle branches, merges and transfers itself. The
building blocks behind that are available as `shall plumbing` for programs and special cases.

| Group | Command | Purpose |
|---|---|---|
| Read | `shall show <id>` | Show a requirement, on request with `--log` or `--versions` |
| | `shall list [--filter <expr>] [--group <group>] [--labels <labels>] [--all]` | Find requirements |
| | `shall diff <anchor> <anchor>`, `shall diff --since-snapshot <snapshot>` | Compare two versions, or everything with an earlier state |
| | `shall check` | Check the repository |
| | `shall outdated <anchor>...` | Show which of the given anchors are no longer current |
| | `shall graph [--filter <expr>] [--group <group>] [--labels <labels>] [--all]` | Write an interactive page of the requirements and their links |
| | `shall prime` | Explain Shall and the repository to an AI agent |
| Write | `shall init` | Create a repository |
| | `shall new --text <text>` | Create a requirement as `draft` |
| | `shall modify <id> --<field> <value>...` | Change one or more fields, including the content |
| | `shall link <id> <type> <id>` | Add a link |
| | `shall unlink <id> <type> <id>` | Remove a link |
| | `shall attach <id> <file>`, `shall detach <id> <name>` | Add, replace or remove an attachment |
| | `shall group`, `shall label` | List and declare groups and labels |
| | `shall field` | List and declare custom fields |
| | `shall snapshot` | List snapshots, or take one with `new` |
| | `shall term` | List terms, show one with `show`, change them with `add`, `modify` and `remove` |
| | `shall recover` | Return an invalid repository to its last valid state |
| Exchange | `shall clone <url>` | Copy a repository |
| | `shall sync` | Exchange changes with the others |
| Partners | `shall remote` | List, connect, update and disconnect partner repositories |

### Preparing an agent

`shall prime` prints an introduction for AI agents: the rules, the most important commands, the
meaning of every status and link, and the groups, labels and fields of the repository. It comes from
the tool itself, so it always matches the installed version.

An agent loses this text when its context is compacted. In Claude Code, a hook runs the command at
the start of a session and after every compaction:

```json
{
  "hooks": {
    "SessionStart": [
      { "hooks": [ { "type": "command", "command": "shall prime" } ] }
    ]
  }
}
```

For other agents, a line in `AGENTS.md` does it: "Run `shall prime` before you work with
requirements, and again after your context was compacted."

### An example

A thermostat has to protect the pipes from frost:

```
$ shall init
$ shall new --text "Below 5 °C room temperature the heating turns on." -m "Pipes must not freeze"
qwjy:a1f0  draft
$ shall new --text "The sensor is accurate to 1 °C." -m "Data sheet of the chosen part"
ynrh:44c7  draft
$ shall link qwjy depends-on ynrh -m "The threshold relies on the accuracy"
$ shall modify qwjy --text "Below 6 °C room temperature the heating turns on." \
    --status active -m "Leave room for the sensor error"
qwjy:a1f0 -> qwjy:d93b  active
```

Later a cheaper sensor is chosen, and `shall` names the requirement that depends on it:

```
$ shall modify ynrh --text "The sensor is accurate to 2 °C." -m "Cheaper part"
ynrh:44c7 -> ynrh:90be  draft
notice: qwjy  affected  depends-on ynrh
```

### Writing

- **One command, one commit.** Every write command either succeeds completely and creates exactly
  one commit, or changes nothing. There is no staging area.
- **New links need existing requirements.** Whoever wants to link a new requirement creates it first
  and uses the ID that `shall new` returns. This follows the usual way of working, from the
  high-level requirement down to its refinements.
- **`--message` (`-m`) is required** for every change to a requirement. It goes into the log and
  into the commit, and it should say why.
- **Author and agent are recorded by `shall`**, not passed with every command. The author is the Git
  author, the agent comes from the environment variable `SHALL_AGENT`. If that is not set, a person
  worked directly. Both are statements, not proof.
- **No overwriting by accident.** If `shall modify` is given an anchor instead of a bare ID, it
  stops when that version is no longer the current one.
- **Nothing is deleted.** Requirements end as `rejected` or `retired`.
- **Long text can be read from standard input**, so that nobody has to fight shell quoting.

### Working together

`shall sync` is the only command needed to work with others. It fetches what is new, merges it,
checks the result and sends the own changes:

```
$ shall sync
received 3, sent 2
```

- **Nothing leaves the own copy unasked.** All other write commands work without a network. What was
  sent cannot be taken back, so sending is a deliberate step.
- **`shall` reminds.** As long as changes have not been sent, every write command says so:

  ```
  $ shall modify qwjy --status active -m "Reviewed"
  qwjy:d93b  active
  2 changes not sent, run: shall sync
  ```

- **Conflicts are rare and explicit.** They only occur if both sides changed the same requirement.
  Nothing is mixed automatically, since the result would be a requirement that nobody has seen.
  Instead, `shall sync` asks:

  ```
  $ shall sync
  conflict 1 of 1: qwjy
    mine    text  "Below 6 °C room temperature the heating turns on."
    theirs  text  "Below 7 °C room temperature the heating turns on."
  [m]ine, [t]heirs, [e]dit, [q]uit? m
  why? 6 °C is enough according to the measurement
  received 3, sent 3
  ```

- **Both sides can be combined.** `e` opens an editor with the differing fields between conflict
  markers. `shall` reads the result and writes hashes and log itself, so the files of the repository
  never contain markers.
- **Agents are never asked.** They get the list of conflicts and call `shall sync` again with the
  decision, if necessary with the final text:

  ```
  $ shall sync --mine qwjy --text "Below 6.5 °C room temperature the heating turns on." \
      -m "Compromise after the measurement"
  ```

- **No half-finished state.** Until the decision everything stays as it was, and work can go on.
- **Several agents in one directory** need neither branches nor `shall sync` among themselves. Their
  commands run one after another.

### Reading

`shall list` gives an overview, sorted by group:

```
$ shall list
ID             STATUS  GROUP     LABELS  MODIFIED           TEXT
kgxgxtkm:9ad4  active  gui:left  hlr     2026-12-26 12:05Z  The start screen shows the temperature.
qkrznhwj:07dd  draft   heating   llr     2026-12-24 08:31Z  The sensor is accurate to 1 °C.
2 requirements
```

Long texts are shortened. Times are always in UTC. Requirements that are `rejected` or `retired` no
longer apply, so they are only shown with `--all`, which also lists the snapshots.

`shall show` shows a single requirement. The log and old versions are only shown on request, and the
output says that they exist.

`shall graph` shows how the requirements are connected. It writes a single HTML file that needs no
network, with the same options as `shall list`:

```
$ shall graph > graph.html
```

The page starts with a map: every requirement is a rectangle in its group, and the darker it is, the
more requirements build on it. Pointing at one shows its text and highlights what it builds on and
what builds on it. A click opens the details, and from there the chain, which leads from the goals to
the requirement and to everything that builds directly on it.

### Output

- **Text is for people.** It is short and may be improved at any time.
- **`--json` is for AI agents and programs.** It works with every command except `shall prime` and
  `shall graph`, its structure is part of the standard, and a JSON Schema describes it exactly.
- **JSON is short by default.** An agent gets what it needs to work with a requirement: ID, version,
  status, last change, group, labels, content, attachments and links. Everything else comes with
  `--full`. The key `omitted` names what was left out, but only if there is something to see.
- **Images must be looked at.** If a requirement has attachments, the output asks to look at them
  and names the commands that write them to files. An agent would otherwise easily overlook them.
- **IDs and hashes are shortened in text and complete in JSON.** A short form can become ambiguous
  over time, so other systems should only store complete anchors.

```
$ shall show qwjy --json
{
  "current": true,
  "requirement": {
    "id": "qwjy...", "version": "d93b...", "status": "active",
    "modified": "2026-12-26T12:05:46Z", "group": ["heating"], "labels": ["hlr"],
    "content": { "text": "Below 6 °C room temperature the heating turns on." },
    "attachment": [],
    "links": [ { "type": "depends-on", "target": "ynrh..." } ],
    "omitted": ["log", "versions"]
  }
}
```

### Checking

Checking happens by itself. Every write command checks the repository before it commits, and
`shall sync` checks the result before it sends anything. It also refuses news whose logs were
changed afterwards. There are two kinds of findings:

- **Errors** make the repository invalid, for example a cycle or an unknown label. The command stops
  and changes nothing.
- **Notices** need attention but are allowed, for example a link to a requirement that is `retired`.
  The command succeeds and names them right away.

`shall check` runs the same checks explicitly on the whole repository. It is not
needed in daily work, but lets CI confirm that a state is valid.

`shall check` verifies the format, required fields and allowed values, hashes and log chains, that
the log matches the current state, that links have an existing target and form no cycles, and that
snapshots are unchanged.

**Changing the repository without `shall` is not supported.** That includes commits and merges with
plain Git and merges in the web interface of a hosting service. `shall init` and `shall clone`
install Git hooks that reject such commits locally. If an invalid state arises anyway, `shall`
reports it as an error and does not try to repair it. `shall recover` returns to the last valid
state in a new commit, so nothing is lost from the history.

**Every copy is a witness.** There are three levels of protection:

| Level | Protects against |
|---|---|
| Log and index | Accidental changes |
| `shall check --history` | Logs changed afterwards, even if all hashes were adapted. Logs may only grow from commit to commit. |
| `shall sync` and recorded commits | A rewritten Git history. Every copy and every project that recorded a commit notices it. |

This does not prevent a forgery, but it does not go unnoticed. Proving who made a change would need
signatures, which may be added later.

**It does not judge content.** It cannot tell whether two requirements contradict each other, or
whether a formal statement matches its text. It provides the reliable basis on which another tool or
an agent can examine that.

## The standard and its implementation

The standard leads. If an implementation differs from it, the standard is right. The project
consists of:

1. **The [requirements](https://github.com/hgn/shall-requirements)**, managed with `shall`. They are
   the standard and the only source for it. If anything else differs from them, it is wrong.
2. **[Test cases](https://github.com/hgn/shall-tests)** with expected results, so that anyone can
   check their own implementation, in any language. Each one names the requirements it checks. JSON
   Schemas for the output of every command are attached to the requirements.
3. **A pilot** of the command `shall`, a single program written in Go that needs nothing but Git. It
   stays in this repository for the time being and exists to find problems in the standard.

Everything in this repository only explains or implements them.

## Open points

- How author and agent can be overridden
- Signed log entries for environments that need proof of who made a change
- Moving a repository to a newer version of the standard
- Trademark check of the name before publication

## License

Do whatever you want with it, nobody has to be named.

- The pilot and the schemas (`cmd/`, `internal/`, `schema/`) are under the
  [BSD Zero Clause License](LICENSE).
- The texts (`README.md`, `foundations.md`) are dedicated to the public domain with
  [CC0 1.0](LICENSE-CC0).

The libraries that the pilot uses have their own licenses.
