# Shall specification

> **Superseded, do not use.** The only source for what has to hold are the
> [requirements](https://github.com/hgn/shall-requirements), and they have changed since. This text is
> no longer maintained. It only stays until the tests of the pilot no longer need its examples.

Version 0.1, draft. Nothing in this document is stable yet.

This document defines the data format of a Shall repository and the behavior of the `shall` command.
The [README](README.md) explains the ideas behind it. If the two differ, this document is right.

## 1. Conventions

The key words MUST, MUST NOT, SHOULD and MAY are to be interpreted as described in RFC 2119 and
RFC 8174 when they appear in capitals.

- **Requirement**: one statement about what has to hold, identified by a UUID.
- **Content**: the part of a requirement that states what is required.
- **Version**: the hash of the content.
- **Anchor**: `<uuid>:<version>`, one exact state of the content of one requirement.
- **Snapshot**: the frozen state of all requirements at one point in time.
- **State**: status, group, labels, rationale, attachments, custom fields, links and version taken
  together.

### 1.1 Names

Group names, labels, partner names, attachment names and the part of a custom field name after `x-`
MUST match `[a-z0-9]+(-[a-z0-9]+)*`.

### 1.2 Strings

All stored strings MUST be normalized:

1. Unicode Normalization Form C
2. line endings are LF, both CR LF and a single CR are converted
3. no characters with the Unicode property White_Space at the beginning or end of the string
4. no control characters except LF and tab

`shall` normalizes its input according to rules 1 to 3 and rejects input that violates rule 4.

### 1.3 Hashes

Unless stated otherwise, a hash is the SHA-256 of the canonical JSON of a value according to RFC
8785 (JSON Canonicalization Scheme), encoded as UTF-8, and written as 64 lowercase hexadecimal
digits. The values that are hashed consist only of strings, booleans, integers, lists and tables.
Integers MUST be between -(2^53 - 1) and 2^53 - 1.

## 2. Repository

A Shall repository is a Git repository with this layout:

```
shall.toml
shall.index
.gitattributes
requirements/
  <uuid>/
    requirement.toml
    log.toml
    versions/
      <version>.toml
    attachments/
      <hash>
snapshots/
  <date>-<hash>/
    meta.toml
    refs.txt
    shall.toml
```

The `.toml` files are TOML 1.0. Unknown keys and unknown files below `requirements/` and
`snapshots/` are errors.
Other files in the root directory, such as a README, are ignored.

Git MUST NOT change the files when it stores them or checks them out. `.gitattributes` MUST
therefore contain the line `* -text`, and no line that matches a possible path of this format may
give `text`, `eol`, `filter`, `ident` or `working-tree-encoding` any other state than unset.

### 2.1 Configuration

`shall.toml` holds what applies to the whole repository:

```toml
spec-version = "0.1"
groups = [["gui"], ["gui", "left"]]
labels = ["adr", "hlr", "llr"]

[field.x-team]
type = "string"
default = ""
content = false

[[remote]]
name = "router"
url = "https://git.example.org/router-req.git"
commit = "a91f4c0d2b7e6358f1a09c4de27b8856031fbd9e"
```

| Key | Meaning |
|---|---|
| `spec-version` | Version of this specification the repository follows. Required. |
| `groups` | Declared groups, each as a path. Every parent of a declared group MUST be declared too. |
| `labels` | Declared labels |
| `field.<name>` | Declared custom fields, see 3.4 |
| `remote` | Partners, see section 6 |

An implementation MUST refuse to work on a repository with a `spec-version` it does not know.

A group or label MUST NOT be removed while the current state of a requirement uses it. Old log
entries do not count. For custom fields see 3.4.

### 2.2 Index

`shall.index` lists every requirement of the repository together with the ID of the head of its log,
see section 5:

```
<uuid> <entry id>
```

There is one line per requirement, with a single space between the two values, sorted by UUID. Every
line ends with LF. The file is empty if there are no requirements. Since requirements are never
deleted, a line MUST NOT be removed.

The index reveals a requirement that is missing, and a log whose latest entries were removed. It is
updated by every command that changes a requirement.

### 2.3 Snapshots

A snapshot freezes the state of the whole repository: all requirements with their links, and the
configuration with the commits of all partners. There is no limit to the number of snapshots. Each
one is a directory `snapshots/<date>-<hash>` with three files.

`refs.txt` names every requirement with its version and the ID of the head of its log:

```
<uuid>:<version> <entry id>
```

There is one line per requirement, including those that are `rejected` or `retired`, with a single
space between the two values, sorted by UUID. Every line ends with LF. The entry determines
everything else, see 5.2, so a snapshot needs no copy of any requirement. The version is there for
readers.

`shall.toml` is an unchanged copy of the configuration of the repository, so groups, labels, custom
fields and partners are frozen as well.

`meta.toml` describes the snapshot:

| Key | Type | Required |
|---|---|---|
| `id` | hash of the table without `id` | yes |
| `name` | string that matches `[a-z0-9]+([.-][a-z0-9]+)*` | yes |
| `description` | string, not empty | no |
| `date` | date and time in UTC, whole seconds | yes |
| `author` | string, `Name <email>` | yes |
| `agent` | string, not empty | only if an agent was involved |
| `refs` | SHA-256 of the bytes of `refs.txt` | yes |
| `config` | SHA-256 of the bytes of `shall.toml` in the snapshot | yes |

`date` is the author date of the commit. For the hash, it is a string as in section 5. The name of
the directory consists of the day of `date` and the first 8 characters of `id`, for example
`2027-01-16-4f1c9a2e`.

The `shall.toml` of a snapshot keeps its `spec-version`. A version of this specification MUST say
how to read the earlier ones. A state from a snapshot is not checked against the configuration in
it.

A snapshot MUST NOT be changed or removed.

## 3. Requirement

The directory name is the ID, a random UUID (version 4) in lowercase with hyphens. An ID MUST NOT be
changed or reused. A requirement MUST NOT be deleted.

`requirement.toml` holds the current state, and only that. The log is in `log.toml`, see section 5.

| Key | Type | In the version | Required |
|---|---|---|---|
| `id` | string, equal to the directory name | no | yes |
| `status` | string, see 3.2 | no | yes |
| `group` | list of strings, see 3.3 | no | yes, may be empty |
| `labels` | list of strings, see 3.3 | no | yes, may be empty |
| `rationale` | string | no | yes, may be empty |
| `attachment` | list of tables, see 3.5 | no | no |
| `x-...` | see 3.4 | no | no |
| `content` | table, see 3.1 | **yes** | yes |
| `link` | list of tables, see section 4 | no | no |

### 3.1 Content and version

| Key | Type | Required |
|---|---|---|
| `text` | string, not empty | yes |
| `formal` | string, not empty | only together with `formal-language` |
| `formal-language` | string, not empty | only together with `formal` |
| `attachment` | list of tables, not empty, see 3.5 | no |
| `x-...` | see 3.4 | no |

`text` and `formal` MUST say the same thing. This cannot be checked mechanically and is up to the
authors. Neither of them takes precedence.

The version is the hash of the `content` table with exactly the keys present in the file. Therefore
identical content has the identical version, and restoring old content restores its version.

`versions/<version>.toml` holds a `content` table and nothing else. The file name MUST be the hash
of that table. There MUST be a file for every version named in the log other than the current one,
and no file for any other version. A file in `versions/` MUST NOT be changed or removed, so after a
restore it may also hold the current version.

### 3.2 Status

| Value | Meaning |
|---|---|
| `draft` | Being worked on, not binding yet |
| `active` | In force, this is what counts |
| `rejected` | Considered and turned down, kept together with the reason |
| `retired` | Was in force once, no longer is |

A new requirement is a `draft` unless stated otherwise. Every change from one value to another is
allowed. The status MUST NOT change as a side effect of another change.

### 3.3 Group and labels

`group` is the path of exactly one declared group, or empty. A requirement belongs to its group and
to all parents of it. On the command line and in text output the path is joined with colons,
`gui:left`.

`labels` is a set of declared labels of any size. It MUST NOT contain duplicates and is stored in
sorted order.

### 3.4 Custom fields

Custom fields start with `x-` and are declared in `shall.toml`:

| Key | Meaning |
|---|---|
| `type` | `string`, `integer` or `boolean` |
| `default` | A value of that type |
| `content` | `true` if the field belongs into `content` and thus into the version |
| `retired` | `true` if the field is no longer in use. Optional, default `false`. |

`shall new` writes every declared field that is not retired explicitly. A requirement that is older
than the declaration may lack the field. It is then treated as having the default value, but the
version is computed without it, so declaring a field never changes an existing version.

Removing a field that never appeared in any requirement or log deletes its declaration. Otherwise
the field is **retired**: the declaration stays, so that existing requirements and logs remain
valid, but the field can no longer be set, is not written into new requirements and is not shown
outside `content`. Declaring it again with the same `type`, `content` and `default` brings it back
into use.

This specification will never define a field that starts with `x-`.

### 3.5 Attachments

A requirement can have any number of attachments, for example a picture of a user interface:

```toml
[[content.attachment]]
name = "mockup"
type = "image/png"
hash = "<hash>"
description = "Status line at the top, temperature in large type in the middle."
```

| Key | Meaning |
|---|---|
| `name` | Unique within the requirement, across both places |
| `type` | Media type according to RFC 6838, in lowercase and without parameters |
| `hash` | SHA-256 of the bytes of the file |
| `description` | What the attachment shows, not empty |

The place decides what an attachment means:

- In `content` it is **binding**. It is part of the version, so a different file or description
  makes a new version. A picture always shows more than is required, therefore `description` says
  which aspects count.
- Outside of `content` it is an **illustration**. It does not affect the version.

Each list is sorted by `name`. The file is stored unchanged as `attachments/<hash>` in the directory
of the requirement. There MUST be a file for every attachment named in the current state, in
`versions/` or in the log, and no other file. A file in `attachments/` MUST NOT be changed or
removed.

## 4. Links

```toml
[[link]]
type = "refines"
target = "<uuid>"
```

| Type | Meaning |
|---|---|
| `refines` | Makes the target more concrete |
| `depends-on` | Only makes sense as long as the target holds |
| `replaces` | Takes the place of the target |

- `target` is a complete UUID. The requirement is looked up in the repository itself first, then
  in its partners.
- The target MUST exist.
- A requirement MUST NOT have two links with the same type and the same target.
- All links of all types together MUST NOT form a cycle between requirements.
- Links are stored only at their origin, sorted by type and target. The opposite direction is
  computed.

A link connects two requirements, not two versions. It always means the current state of its target.
Whoever needs a fixed state uses a snapshot, see 2.3.

## 5. Log

The file `log.toml` of a requirement contains the log as a list of tables with the name `entry`,
each one after its predecessors, and nothing else. Each one MUST be
written with the heading `[[entry]]`:

```toml
[[entry]]
id = "<entry id>"
prev = ["<entry id>"]
version = "<version>"
date = 2027-01-15T19:00:00Z
author = "Hagen <hagen@example.org>"
message = "Reviewed against the user tests."

[entry.set]
status = "active"
```

`shall` only appends to this file. When copies are merged, the entries of the other side are added
after those of the current branch, so the order can differ between copies until they are exchanged.
What counts are the values of an entry, not its formatting.

Every change of the state adds exactly one entry per command and requirement, no matter how many
things the command changes. A command that changes nothing adds no entry. Existing entries MUST NOT
be changed or removed. The only exception is `shall recover`, which returns to an earlier state.

| Key | Type | Required |
|---|---|---|
| `id` | hash of the entry without `id` | yes |
| `prev` | list of entry IDs | yes, empty in the first entry |
| `version` | version after the change | yes |
| `date` | date and time in UTC, whole seconds | yes |
| `author` | string, `Name <email>` | yes |
| `agent` | string, not empty | only if an agent was involved |
| `message` | string, not empty | yes |
| `link-add` | list of strings, `<type> <uuid>`, sorted | only if not empty |
| `link-remove` | list of strings, `<type> <uuid>`, sorted | only if not empty |
| `set` | table with the new values of changed fields outside `content` | only if not empty |

Together with the index, the log reveals accidental changes. Whoever recomputes all hashes and
adapts the index leaves a repository that looks valid on its own. The comparison with the Git
history finds that, see 7.1. Proof of authorship needs signatures, which this version does not
define.

`date` is the author date of the commit. For the hash, it is a string of the form
`2026-12-25T18:00:00Z`.

The first entry sets all fields of the new requirement. A change of the attachments outside
`content` puts the complete new list into `set`, as `attachment`.

### 5.1 Structure

- Exactly one entry has an empty `prev`. All others name one entry, or two different ones in the
  case of a merge.
- No two entries have the same ID.
- Every entry stands after the entries it names in `prev`.
- Exactly one entry, the **head**, is not named by any other. It is the last one in the file.

### 5.2 Replay

The state after an entry is defined as follows:

1. Start with the state after the first entry in `prev`, or with an empty state.
2. Apply `set`, then `link-remove`, then `link-add`.
3. Take over `version`.

Removing a link that does not exist, or adding one that does, is an error. A missing `attachment`
list is equal to an empty one.

The state after the head MUST equal the state in `requirement.toml`.

In a merge entry, `set`, `link-add` and `link-remove` are therefore relative to the first
predecessor. The second one only records where the other changes came from.

## 6. Partners

A `remote` table connects another Shall repository:

| Key | Meaning |
|---|---|
| `name` | Unique name within the repository |
| `url` | Address in any form Git accepts |
| `commit` | Complete ID of the commit that is used |

- Partners are read-only and always read at the recorded commit.
- Partners of partners are included, each at the commit its own repository records.
- If the same requirement can be reached with different current versions, this is reported as a
  notice and not resolved. For looking up a link, the own repository comes first, then the partners
  in the order of `shall.toml`, then their partners.
- A relative `url` is relative to the repository whose `shall.toml` contains it.

## 7. Checks

Findings are either errors, which make the repository invalid, or notices.

| Code | Kind | Finding |
|---|---|---|
| `format` | error | Invalid TOML, unknown key or unneeded file, missing key, wrong type, string not normalized |
| `undeclared` | error | The current state uses a group or label that is not declared, or a custom field is not declared |
| `version-hash` | error | A file in `versions/` does not match its name |
| `version-missing` | error | A version named in the log has no content |
| `attachment-hash` | error | A file in `attachments/` does not match its name |
| `attachment-missing` | error | The file of an attachment does not exist |
| `index` | error | `shall.index` names a requirement that does not exist, lacks one, names a different head, or is not in the form of 2.2 |
| `gitattributes` | error | A rule for `.gitattributes` in section 2 is violated |
| `log-hash` | error | The ID of a log entry does not match the entry |
| `log-structure` | error | A rule of 5.1 is violated |
| `log-replay` | error | The log does not lead to the current state |
| `link-target` | error | The target does not exist |
| `link-duplicate` | error | Two links with the same type and target |
| `link-cycle` | error | Links form a cycle |
| `remote-missing` | error | A partner has not been fetched at the recorded commit |
| `snapshot-hash` | error | The ID, the directory name, `refs` or `config` of a snapshot does not match |
| `snapshot-ref` | error | A snapshot names a requirement or log entry that does not exist, or a version that does not belong to the entry |
| `snapshot-name` | notice | Several snapshots have the same name |
| `inactive-target` | notice | A `draft` or `active` requirement refines or depends on a `rejected` or `retired` one |
| `diverging` | notice | Partners bring different current versions of the same requirement |
| `remote-rewritten` | notice | The history of a partner was rewritten, reported by `shall sync` |
| `remote-unreachable` | notice | A partner could not be fetched, reported by `shall sync` |

A finding concerns the requirement in which it occurs, for links the one they start from.
`link-cycle` and `diverging` concern all requirements involved.

Checks are deterministic, do not use a model and do not judge content.

### 7.1 Comparison with the history

Logs only grow. `shall check --history` verifies this for all commits that lead to the current one.
It is a separate option because it has to read the whole history.

A commit is **sound** if

1. it has none of the errors above, not counting `remote-missing`,
2. for every requirement, its log contains all entry IDs that the nearest sound commits before it
   contain, on each line of parents, and
3. it contains all snapshots that these commits contain.

Commits are ignored if neither they nor any of their ancestors have a `shall.toml`. Replacement
objects of Git (`git replace`) are ignored too. Commits that are not sound are skipped when looking
for the nearest sound ones, so a manipulation does not become the new reference.

| Code | Kind | Finding |
|---|---|---|
| `history` | error | The current commit is not sound. The entries, requirements or snapshots that are missing are named. |
| `history-repaired` | notice | An earlier commit is not sound, but the current one is |
| `history-incomplete` | notice | The history is cut off, for example in a shallow clone, and was only checked up to that point |

In a history that is cut off, the result is unreliable in both directions: a forgery may lie before
the cut, and an error may already be repaired there.

A manipulated snapshot that was added as a new one is not found by any check, since there is nothing
to compare it with.

This comparison only sees the history that is present. That the history itself was rewritten shows
in every copy that knows the earlier state: `shall sync` checks it, and a commit recorded by
another project is no longer part of the history.

## 8. The `shall` command

### 8.1 General rules

- **Short forms.** UUIDs, versions and commits may be shortened to a prefix of at least four
  characters. If a prefix matches more than one candidate, the command fails and lists them.
- **Bare ID.** Where an anchor is allowed, a bare ID means the current version.
- **Snapshots.** `<snapshot>` stands for the name of a snapshot, its directory name, or its ID,
  which may be shortened. A complete name takes precedence. If several snapshots have the same
  name, the command fails and lists them.
- **Field options.** Every field is set with an option of the same name: `--text`, `--formal`,
  `--formal-language`, `--status`, `--group`, `--labels`, `--rationale` and `--x-...`. Whether a
  field belongs into `content` follows from its definition. `--group` takes the form `gui:left`,
  `--labels` a complete list separated by commas. An empty value clears `--group`, `--labels` or
  `--rationale`. An empty `--formal` also clears `formal-language`.
- **Options.** `--name value` and `--name=value` are the same. Options and arguments may be mixed in
  any order. No option may be given twice.
- **Standard input.** The value `-` is read from standard input, at most once per command.
- **Author and agent.** The author is the Git author. The agent is the value of the environment
  variable `SHALL_AGENT`, if it is set and not empty.

### 8.2 Writing

Every write command

1. fails if a file named in section 2 has uncommitted changes, including new files,
2. checks the whole repository before and after the change and fails if there is an error other
   than `remote-missing`,
3. creates exactly one commit whose message starts with the value of `-m`,
4. reports the notices about links that start or end at a changed requirement, names the affected
   requirements, and the reminder of
   8.5.

Write commands on the same repository run one after another. A second one waits until the first has
finished, so several agents can work in the same directory.

`shall sync` and the commands of 8.6 deviate from this where 8.5 and 8.6 say so.

If it fails, it MUST leave the repository unchanged. If there is nothing to change, it succeeds
without a commit. `-m <message>` is required for every command that changes a requirement and
optional for the others, where the default message is the command with its arguments, for example
`group add gui:left`.

| Command | Effect |
|---|---|
| `shall init [<directory>] [--object-format sha1\|sha256]` | Create a repository with an empty configuration |
| `shall new --text <text> [<field option>]... -m <message>` | Create a requirement, print its anchor |
| `shall modify <id> <field option>... -m <message>` | Change one or more fields |
| `shall link <id> <type> <id> -m <message>` | Add a link |
| `shall unlink <id> <type> <id> -m <message>` | Remove a link |
| `shall attach <id> <file> --description <text> [--content] [--name <name>] [--type <type>] -m <message>` | Attach a file, or replace the attachment with the same name |
| `shall detach <id> <name> -m <message>` | Remove an attachment |
| `shall group add\|remove <group>` | Declare a group and its parents, or remove an unused one |
| `shall label add\|remove <label>` | The same for a label |
| `shall field add <name> --type <type> --default <value> [--content]` | Declare a custom field |
| `shall field remove <name>` | Remove or retire a custom field, see 3.4 |
| `shall remote add <name> <url>` | Connect a partner at the newest commit of its default branch |
| `shall remote remove <name>` | Disconnect a partner. Fails if a link needs it, or if that cannot be determined because a partner is missing. |
| `shall remote update <name> [<commit>] [--accept-rewritten]` | Move a partner to the given or the newest commit |
| `shall snapshot new --name <name> [--description <text>]` | Freeze the current state |
| `shall recover [--history] [--discard] [--dry-run]` | Return to the last valid state |

`shall init` changes nothing in an existing Shall repository. It fails inside the working tree of a
Git repository that has commits but no `shall.toml`. It also fails if `--object-format` contradicts
the format of an existing repository. An existing `.gitattributes` is extended.

New repositories use the Git object format `sha1` regardless of the Git configuration, because a
repository can only be a submodule of a project with the same format, and hosting services support
it everywhere. The hashes of this specification are always SHA-256.

If `modify`, `link`, `unlink`, `attach` or `detach` is given an anchor as its first argument, it
fails unless that version is the current one. The target of a link is always given as an ID, never
as an anchor.

**Affected requirements.** If a command changes the content of a requirement, or its status to
`rejected` or `retired`, it reports every requirement that is `draft` or `active` and refines it or
depends on it with the notice `affected`, unless the same command changed the content of that
requirement too. This notice is not a finding of section 7 and appears only once. `shall diff` finds
the same requirements later. Changes that arrive with `shall sync`, `shall plumbing merge` or `shall
remote update` are reported in the same way.

Setting a field to the value it has, or to its default if the requirement lacks it, is no change,
and neither is adding a link that exists. Removing a link or an attachment that does not exist is an
error.

**Snapshots.** `shall snapshot new` prints the directory name and the name of the new snapshot. It
fails if the name is already used. Taking a snapshot of an unchanged state is allowed.

**Attaching.** `--content` makes the attachment binding. Without `--name`, the name is the file name
in lowercase, without its extension, with every run of characters not allowed replaced by one hyphen
and none at the beginning or end. `Main View (v2).png` becomes `main-view-v2`. Without `--type`, the
type follows from the extension according to Appendix B, and the command fails if it is not listed
there. The file `-` is standard input and requires both options. If the name is already used in the
other place, the command fails, so a binding attachment never becomes an illustration by accident.

**Recovering.** An invalid repository rejects all other write commands. `shall recover` looks for
the newest commit without errors, following first parents, and restores all files named in section 2
from it in a new commit. `remote-missing` does not count as an error here, and earlier commits with
an unknown `spec-version` are skipped. If the current commit has an unknown one, the command fails,
so that an old tool never takes back the work of a newer one. The output names the commits whose
changes are taken back; they remain in the Git history. Uncommitted changes make the command fail,
unless `--discard` allows it to throw them away. `--dry-run` only shows what would happen. In a
valid repository there is nothing to commit. With `--history`, `shall recover` looks for the newest
sound commit according to 7.1 instead of the newest one without errors. This also takes back
legitimate changes and snapshots made after a manipulation, which then have to be repeated. The
command fails if the history is cut off, or if the result would still not be sound.

### 8.3 Reading

| Command | Result |
|---|---|
| `shall show <id or anchor> [--full] [--log] [--versions]` | One requirement with its links in both directions |
| `shall show <id> --snapshot <snapshot> [--full]` | The same at the time of a snapshot |
| `shall show <id> --snapshot <snapshot> --attachment <name>` | An attachment at the time of a snapshot |
| `shall list [--filter <expr>] [--group <group>] [--labels <labels>] [--snapshot <snapshot>] [--all] [--full]` | All matching requirements, optionally at the time of a snapshot |
| `shall show <id or anchor> --attachment <name>` | The unchanged bytes of one attachment |
| `shall diff <anchor> <anchor>` | Differences between two versions |
| `shall diff <snapshot> [<snapshot>]` | Differences between two snapshots, or between a snapshot and the current state |
| `shall snapshot` | All snapshots, the newest first |
| `shall check [--history]` | All findings in the whole repository, optionally compared with its history |
| `shall outdated [--against <snapshot, commit or branch>] <anchor>...` | Anchors that are no longer current |
| `shall group`, `shall label`, `shall field` | The declarations |
| `shall remote` | Partners, and whether a newer commit has been fetched |
| `shall prime` | An introduction for AI agents, see below |

- For an anchor with an old version, `show` returns the old content and says that it is not current.
  Everything outside `content` is always the current state.
- `show` lists attachments with name, type, size and description, but never outputs their data
  unasked. `--attachment` refuses to write binary data to a terminal, that is, data that is not
  valid UTF-8 or contains control characters other than LF, CR and tab. It fails if the file does
  not match its hash. For an old anchor, the attachments of the old content come first, then the
  current illustrations. If both have an attachment with the requested name, the one in `content` is
  returned.
- `--group` and `--labels` with an undeclared name are an error. With `--snapshot`, the
  configuration of the snapshot counts.
- If a requirement that is output has errors, the command MUST report them. It still succeeds. For
  `outdated`, this applies to all requirements named by the anchors.
- `list` sorts by group, with each group before its subgroups and requirements without a group last,
  and then by ID. It leaves out requirements that are `rejected` or `retired`, unless `--all` is
  given. With `--json`, it says how many of them match.
- `list --all` also lists all snapshots, in a second table after the requirements, unless
  `--snapshot`, `--filter`, `--group` or `--labels` is given.
- The text output of `list` is a table with a heading and the columns ID with version, status,
  group, labels, last change and text. The text is shortened to the width of the terminal. If the
  output is not a terminal, the width is 100 characters. At least 10 characters of text are shown,
  even if a row then exceeds the width.
- If several conditions are given, all of them must hold. `--group` includes all
  groups below. `--labels` requires all labels given.
- `--filter` takes an expression in CEL, see below.
- Whatever else is left out MUST be mentioned, for example the existence of the log or shortened
  text. The table of `list` only has to mark shortened text.

**Filters.** `--filter` takes an expression in the
[Common Expression Language](https://github.com/google/cel-spec) (CEL) with its standard functions
and macros. It is evaluated for each requirement and MUST yield a boolean.

- The variable `req` is the requirement in the form that `--full` yields in 8.7, without `omitted`.
- All keys are always there. `formal` and `formal-language` are empty strings if they are missing,
  `attachment` is an empty list in both places, and custom fields have their default.
- Names with a hyphen are written in brackets, such as `req["x-team"]`.
- `modified` is a string. Since all times have the same form, strings can be compared directly.
  `timestamp(req.modified)` allows calculations.
- Only requirements that match `--group` and `--labels` are evaluated, including those that are
  `rejected` or `retired`.
- An unknown key, a wrong type or a result that is not a boolean makes the command fail, even if
  that only shows for one requirement. The rules of CEL apply: in `false && req.unknown` the second
  part does not matter, so it is no error. An implementation may limit the length and the cost of an
  expression. Going beyond that makes the command fail too, never yields a part of the result.

| Example | Finds |
|---|---|
| `req.status == "active" && "hlr" in req.labels` | Active high-level requirements |
| `"llr" in req.labels && !req.links.exists(l, l.type == "refines")` | Low-level requirements without a parent |
| `"hlr" in req.labels && !req.backlinks.exists(l, l.type == "refines")` | High-level requirements that nothing refines |
| `req.modified >= "2026-12-01"` | Changes since the beginning of December 2026 |
| `req.content.formal == ""` | Requirements without a formal statement |

**States from a snapshot.** With `--snapshot`, a requirement has the state after the log entry that
the snapshot names. This applies to all fields, links in both directions, the content and
`modified`. Groups, labels and custom fields with their defaults follow the configuration in the
snapshot. Links to partners are looked up at the commits in the configuration of the snapshot. If
such a commit is not there, this is reported as `remote-missing`, and the command still succeeds. A
requirement that did not exist yet is an error for `show`.

**Comparing snapshots.** `shall diff` compares the first state with the second one and reports:

| Result | Requirements |
|---|---|
| `new` | Only in the second state |
| `missing` | Only in the first state |
| `changed` | In both states, with a different content, different fields or different links. A custom field that only one configuration declares counts if the requirement has a value for it. |
| `affected` | In both states with the same content, but in the second one it is `draft` or `active` and refines or depends on a requirement whose content differs, or that became `rejected` or `retired` |

A requirement can be both `changed` and `affected`. An argument is taken as a complete snapshot name
or directory name first, then as an anchor, then as a shortened snapshot ID. For `outdated
--against`, a snapshot comes before a branch of the same name. Partners are included when looking
for the cause of `affected`, but their own differences are not listed.

**Introduction for agents.** `shall prime` prints everything an agent has to know to work with the
repository, as plain text that is put into its context. It always describes the installed version.
The wording is up to the implementation, but the text MUST contain

- the rules: no direct access to the files, no use of Git, `--json` for all other commands
  except when writing attachments to files, no
  invented IDs, a reason with every change, `SHALL_AGENT`,
- the commands to start with, to find, to change and to exchange requirements,
- the meaning of every status, every type of link, the fields, versions, anchors and snapshots,
- what to do about attachments, affected requirements and conflicts,
- the advice to run `shall prime` again if the text is no longer in the context, and
- the groups, labels and custom fields of the repository, and the number of requirements by status
  and of snapshots.

The part that does not depend on the repository SHOULD NOT exceed 5000 characters. Outside of a
Shall repository, `shall prime` prints only this part and says so. Like `--help`, it has no JSON
form.

### 8.4 Outdated anchors

`shall outdated` compares each anchor with the given snapshot, commit or branch, by default with the
commit that is checked out, and reports:

| Result | Condition |
|---|---|
| `unknown` | The requirement or the version does not exist there |
| `changed` | The requirement has a different current version |
| `ended` | The requirement is `rejected` or `retired` |

`changed` and `ended` can apply together. A `draft` is not reported, because work on tests or
evidence may start before a requirement is `active`. An anchor that is newer than the given commit
is `unknown` there.

For `changed`, the current version and the messages of the entries that changed the content are
included, except for all entries with the version of the anchor and all their predecessors.

Bare IDs are not accepted, because they always mean the current version. `shall outdated -` reads
the anchors from standard input, separated by whitespace.

### 8.5 Exchange

| Command | Effect |
|---|---|
| `shall clone <url> [<directory>]` | Copy a repository, including its partners |
| `shall sync [<url>]` | Exchange changes with the origin, ask about conflicts in a terminal |
| `shall sync [--mine <ids>] [--theirs <ids>] [<field option>]... -m <message>` | The same, with conflicts decided by options |

The **origin** is the repository that all copies exchange their changes with. `shall clone` sets it.
In a repository made with `shall init`, the first `shall sync <url>` does. Another address given
later replaces it once the exchange has succeeded. Without an origin and an address, `shall sync`
fails.

`shall sync`

1. fetches news from the origin and from all partners, including the partner commits that snapshots
   name,
2. merges the branch of the same name at the origin into the current one,
3. checks the result according to section 7 and compares it with the history according to 7.1, from
   the last common commit on,
4. sends the current branch to the origin, and creates it there if necessary.

If only one side has changes, no merge commit is created. Otherwise its message starts with the
value of `-m`, which is only required to decide conflicts with options. Without `-m`, it starts with
the messages of the decisions, or with `sync` if there were none. If the origin has commits but none
in common with the current branch, `shall sync` fails. If the origin has changed again before step
4, `shall sync` starts over. It never overwrites anything at the origin and never moves the recorded
commit of a partner. If it fails or a conflict stays undecided, the current branch stays as it was,
and only what was fetched is kept. If only step 4 fails, the merge is kept as well, and the next
`shall sync` sends it.

**Merging requirements.** A requirement changed on one side only is taken over from that side. A
requirement changed on both sides is always a conflict, even if the changes concern different
fields.

**Conflicts.** A conflict is shown with the fields in which the two sides differ. All conflicts have
to be decided in one call, and nothing is recorded or sent before that. There is no pending state:
if a call ends without all decisions, every other command keeps working, and the next `shall sync`
reports the conflicts again.

**Deciding in a terminal.** `shall sync` asks about one conflict after the other. The answers are to
take the own side, to take the other side, to combine both in an editor, or to quit, which changes
nothing. For each decision it also asks for the message, unless `-m` is given. It only asks if
standard input and output are a terminal, `--json` is not given and `SHALL_AGENT` is not set.
Otherwise it lists all conflicts and the command that decides them, and ends.

**Deciding with options.** `--mine` selects the state of the current branch, `--theirs` the state at
the origin. Both take a list of IDs separated by commas. Naming a requirement twice or one without a
conflict is an error. If there is exactly one conflict, field options can be added. They change the
selected state before it is recorded, so a combination does not need a second step. Conflicts that
are not named are asked about or listed as described above.

**Combining in an editor.** `shall` opens the editor that Git would use for a commit message, with a
temporary file outside the repository. It contains every field in which the two sides differ, with
both values between the conflict markers of Git. Links and attachments appear as one line each and
can only be kept or removed. The files of the repository never contain markers. The form of the
temporary file is not specified. If a marker is left, a value is not valid or the editor reports an
error, `shall` says so and asks about the same conflict again. The edited text is not lost by that.

Other write commands do not have to wait while `shall sync` waits for an answer. If one of them
changes a requirement in conflict, the decisions do not count and the call fails. If a call ends
without success after an editor was used, the temporary file is kept and its path is named.

A decision given as an option only counts for what was fetched before. If step 1 brings a further
change to a requirement named in the call, the call ends with this conflict and decides nothing.

A decision is a log entry with two predecessors: the head of the current branch first, the head of
the other side second. The log keeps the entries of both sides.

**Checking what comes in.** If the result is not sound in the sense of 7.1, for example because a
log was rewritten at the origin, `shall sync` names the requirements and fails. Nothing is taken
over and nothing is sent. The way out is `shall recover --history` followed by `shall sync` in a
copy that has the manipulated state. Afterwards the other copies accept the origin again and report
`history-repaired`. `shall clone` makes the same comparison for the whole history. It reports the
findings but still succeeds, so that the copy can be used for the repair. `remote-missing` neither
prevents an exchange nor any other write command, it is only reported. Only a new link to a
requirement that cannot be found because of it is refused. A manipulation that is already part of
the current branch is not noticed here, only by `shall check --history`.

**Other files.** Files not named in section 2 are merged by Git. If that yields a conflict,
`shall sync` fails and names them.

**Merging snapshots.** The snapshots of both sides are kept. If both sides used the same name, this
is reported as `snapshot-name`.

**Merging the index.** It is written anew from the merged requirements, so it never causes a
conflict. A requirement that is listed on either side MUST be present in the result.

**Merging the configuration.** Declarations added or removed on one side are taken over. A
declaration that was removed on one side stays if the merged requirements need it. If both sides
moved a partner and one of the two commits descends from the other, the later one is used. If both
sides declare the same field or partner differently in any other way, the merge fails and names the
declaration, which then has to be changed on one side. The merge also fails if the result contains
an error.

**Reminder.** Every write command and `shall check` report how many commits have not been sent to
the origin and how many fetched ones have not been merged, and name `shall sync`. This uses only
what was fetched last and never the network. Nothing is reported if both numbers are zero or if
there is no origin. The exit code is not affected.

**Rewritten history.** If the newest commit of the branch at the origin does not descend from the
one fetched before, its history was rewritten. `shall sync` then keeps the earlier state and fails.
Rewriting the history of the origin is not supported, and there is no command to accept it. Whoever
does it anyway has to replace all copies by hand, with a new `shall clone` in which changes that
were not sent are repeated. For an address that is used for the first time, there is no earlier
state to compare with. If the newest commit of a partner does not descend from the recorded one, its
earlier state is kept as well, but the exchange continues and the partner is reported with the
notice `remote-rewritten`. A partner that cannot be reached is reported as `remote-unreachable`.
`shall remote update` refuses a commit that is neither before nor after the recorded one in the
history, unless `--accept-rewritten` is given.

### 8.6 Plumbing

The following commands are the building blocks for programs and special cases. They are not needed
in daily work. `shall --help` SHOULD mention `shall plumbing` in a single line, and `shall plumbing
--help` lists the commands. The rules of section 8 apply to them as well.

| Command | Effect |
|---|---|
| `shall plumbing apply -m <message>` | Run several operations from standard input |
| `shall plumbing branch` | List branches |
| `shall plumbing branch <name> [--worktree <directory>]` | Switch to a branch and create it if necessary, optionally in its own worktree |
| `shall plumbing merge <branch> [--mine <ids>] [--theirs <ids>] [<field option>]... [-m <message>]` | Merge a branch into the current one, with the rules of 8.5. Never asks. |
| `shall plumbing fetch` | Step 1 of `shall sync`, for all branches |
| `shall plumbing push` | Step 4 of `shall sync`. Fails if the origin has news. |

`shall plumbing apply` reads one operation per line: `new`, `modify`, `link`, `unlink`, `attach` or
`detach` with the arguments above, without `-m`. Words are separated by spaces and may be quoted
with `'` or `"`. Inside double quotes, a backslash escapes `"` and `\`. A quoted word may span
several lines. Empty lines and lines that start with `#` are ignored. Every operation sees the
effects of the preceding ones. All operations together make one commit and at most one log entry per
requirement. They can only refer to IDs that existed before the call.

### 8.7 Output

The default output is short text for people. Its form is not specified, and neither programs nor AI
agents should rely on it. Their interface is `--json`. It is never turned on implicitly, not even by
`SHALL_AGENT`, so the same command always has the same output. Text shortens UUIDs to 8 characters
and all hashes to 4, so an anchor looks like `30d0da34:9ad4`. If that is ambiguous, all UUIDs or all
hashes of the output are extended to the same length, until each is unique: a UUID in the whole
repository, a version or log entry within its requirement, a commit within Git, and any other hash
within the output.

All times are in UTC, in every output and regardless of the settings of the computer: in JSON as
`2026-12-26T12:05:46Z`, in text as `2026-12-26 12:05Z`.

With `--json`, every command writes exactly one JSON object to standard output. The directory
`schema/` of this standard contains a JSON Schema (draft 2020-12) for the output of each command.
The output of a command that failed follows `error.json` instead. If a schema and this text differ,
the text is right. `--help` and `shall prime` always print text. IDs, versions and commits are
always complete. The object contains the keys for the command and, if there are any, `notices`:

| Command | Keys |
|---|---|
| `new`, `modify`, `link`, `unlink`, `attach`, `detach`, `plumbing apply` | `commit`, `changed`: list of `id`, `from`, `to`, `status` |
| `show` | `requirement`, `current`: whether the version shown is the current one |
| `show --attachment` | `attachment` with its keys and `data` in Base64 |
| `list` | `requirements`, `ended`: number of matching requirements left out because they are `rejected` or `retired`, `snapshots`: only if they are listed |
| `diff` of anchors | `from`, `to`: each an `anchor` and the `content` |
| `diff` of snapshots | `from`, `to`: ID of the snapshot, `to` is `null` for the current state, `new` and `missing`: lists of IDs, `changed`: list of `id`, `from`, `to` (versions) and `fields`, `affected`: list of `id` and `links` |
| `snapshot` | `snapshots` |
| `snapshot new` | `commit`, `snapshot` |
| `check` | `errors` |
| `recover` | `discarded`: list of files, `commit`, `restored`: the commit returned to, `taken-back`: list of commits |
| `outdated` | `compared-with`: commit or ID of the snapshot, `current`: number of current anchors, `outdated`: list |
| `group`, `label`, `field`, `remote` | `groups`, `labels`, `fields` or `remotes` as in `shall.toml` |
| `sync` | `commit`, `received` and `sent`: numbers of commits, `conflicts` |
| `plumbing branch` | `current`, `branches` |
| `plumbing merge` | `commit`, `conflicts` |
| all others | `commit` |

`from` is `null` for a new requirement. `commit` is `null` if there was nothing to commit or if
there are conflicts. `conflicts` is a list of `id`, `mine` and `theirs`, the latter two being
requirement objects as with `--full`, without `backlinks`. It is empty if there are none. All
writing forms of `group`, `label`, `field` and `remote` add `commit`. An entry in `remotes`
additionally contains `newest`, the newest commit fetched. An entry in `outdated` contains `anchor`,
`results`, and, if known, `current` (anchor), `status` and `messages`. An `unknown` anchor is
returned as it was given. In `changed`, `fields` lists the names of everything outside `content`
that differs, including `links`. In `affected`, `links` lists the links that lead to the cause. A
snapshot contains the keys of `meta.toml` except `refs` and `config`, and `requirements`, the number
of requirements it names.

A **requirement** object is short by default, since every key costs an agent part of its context.
The option `--full` of `show` and `list` adds the rest:

| Key | `show` | `list` | Meaning |
|---|---|---|---|
| `id`, `version`, `status` | always | always | |
| `modified` | always | always | Date of the head of the log, that is, of the last change of any kind |
| `group`, `labels` | always | always | Empty lists if there are none |
| `content` | always | always | Complete, including custom fields and binding attachments |
| `attachment` | always | `--full` | Attachments outside `content` |
| `links` | always | `--full` | List of `type` and `target` (ID) |
| `rationale` | `--full` | `--full` | |
| custom fields outside `content` | `--full` | `--full` | All declared ones |
| `backlinks` | `--full` | `--full` | List of `type` and `source` (ID) |
| `log` | `--log` | never | |
| `versions` | `--versions` | never | Maps each version to its content |
| `omitted` | always | always | Names of the keys that were left out |

- `omitted` only names keys that would say something: not those with an empty value, a custom field
  with its default, or `versions` if there is only one. Whatever is neither present nor named in
  `omitted` is therefore empty or has its default.
- Each attachment also has its `size` in bytes, which is not part of the version.

**Attachments have to be looked at.** If the requirement shown by `show` has attachments, the output
contains a notice with the code `view-attachments`. Its `message` asks to look at them before
working with the requirement, and names each one and a command that writes it to a file. The command
does not use `--json`, because image data in Base64 fills the context of an agent without showing it
the image. The text output contains the same request. This notice is not a finding of section 7.

A **finding** in `errors` or `notices` contains `code`, `message` and `ids`, the list of the
requirements concerned. Reading commands add `errors` if a requirement they output has any.

The reminder of 8.5 is the key `sync-needed` with the numbers `unsent` and `unmerged`. It is left
out if there is nothing to report.

If a command fails, the object contains only `error`, with `errors` if checks failed:

```json
{"error":{"message":"the result would be invalid","errors":[{"code":"link-cycle","ids":["<uuid>"],"message":"..."}]}}
```

Programs MUST ignore keys they do not know.

### 8.8 Exit codes

| Code | Meaning |
|---|---|
| 0 | Success, including notices |
| 1 | `check` found errors, `outdated` reported anchors, or `sync` or `plumbing merge` found conflicts |
| 2 | The command failed |

### 8.9 Changes without `shall`

Changing a repository without `shall` is not supported. `shall init` and `shall clone` SHOULD
install Git hooks that reject commits and merges made without `shall` if they change files named in
section 2. Existing hooks are kept. Hooks only help against mistakes, since Git can bypass them. An
implementation MUST NOT repair an invalid repository silently. The supported way out is `shall
recover`.

## 9. Conformance

- A **repository** conforms if it follows sections 1 to 6, that is, if section 7 yields no errors.
- An **implementation** conforms if it follows this specification for all repositories and commands.
  A tool that only reads repositories conforms if it follows sections 1 to 7.

## Appendix A: Example with hashes

All hashes in this example are real and can be used to check an implementation.

The content

```toml
[content]
text = "The interface reacts without a noticeable delay."
```

has the canonical JSON

```json
{"text":"The interface reacts without a noticeable delay."}
```

and therefore the version `8e89f64d6a4f8dd2dc5b38f334ee2413b6e3ce2f8a1e75f3fc0983a5bbea9b95`.

A requirement that refines it, in the file
`requirements/3f9a6c1e-52d7-4b08-9e3a-7c15d0f2a864/requirement.toml`:

```toml
id = "3f9a6c1e-52d7-4b08-9e3a-7c15d0f2a864"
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
target = "b2107f4d-8e35-4c9a-a1d6-0f93e7b5c218"
```

Its log, in the file `log.toml` in the same directory:

```toml
[[entry]]
id = "d076794fef173407ea516d85099cc82c889405de758790189d4ee690c940d5f2"
prev = []
version = "70c1ca606f4b6b5500852dd788d151c7af49a6b98a7fd90e600c0980e2b01c5d"
date = 2026-12-25T18:00:00Z
author = "Hagen <hagen@example.org>"
message = "Initial version, 100 ms."
link-add = [
    "refines b2107f4d-8e35-4c9a-a1d6-0f93e7b5c218",
]

[entry.set]
status = "draft"
group = ["gui", "left"]
labels = ["llr"]
rationale = ""
x-team = "network"

[[entry]]
id = "49269395c3f6b4491ac3b44d79bc0ec98956855e1c63fa1bbf5e0d1bd35efdae"
prev = [
    "d076794fef173407ea516d85099cc82c889405de758790189d4ee690c940d5f2",
]
version = "0d6ee7369bd088f0ee6f912a19a6a4c5d36c1c381e91f38656a19c233dbbabb9"
date = 2027-01-14T10:30:00Z
author = "Hagen <hagen@example.org>"
agent = "claude-code"
message = "User tests: input feels sluggish above 60 ms."

[[entry]]
id = "f2ddd6e9af311dcab8ab97ce392ba72ca35bb370cf3188b8b359a2e0b72d24f0"
prev = [
    "49269395c3f6b4491ac3b44d79bc0ec98956855e1c63fa1bbf5e0d1bd35efdae",
]
version = "0d6ee7369bd088f0ee6f912a19a6a4c5d36c1c381e91f38656a19c233dbbabb9"
date = 2027-01-15T19:00:00Z
author = "Hagen <hagen@example.org>"
message = "Reviewed against the user tests."

[entry.set]
status = "active"
rationale = "Tests with 80 ms and 60 ms showed that users notice the delay."
```

The superseded version, in the file
`versions/70c1ca606f4b6b5500852dd788d151c7af49a6b98a7fd90e600c0980e2b01c5d.toml`:

```toml
[content]
text = "The service responds within 100 ms."
```

The ID of the first log entry is the hash of this canonical JSON, which is a single line:

```json
{"author":"Hagen <hagen@example.org>","date":"2026-12-25T18:00:00Z","link-add":["refines b2107f4d-8e35-4c9a-a1d6-0f93e7b5c218"],"message":"Initial version, 100 ms.","prev":[],"set":{"group":["gui","left"],"labels":["llr"],"rationale":"","status":"draft","x-team":"network"},"version":"70c1ca606f4b6b5500852dd788d151c7af49a6b98a7fd90e600c0980e2b01c5d"}
```

A snapshot of a repository that contains only the requirement `3f9a...`, with the link left out of
consideration, consists of the file `snapshots/2027-01-16-b5636bb2/refs.txt`:

```
3f9a6c1e-52d7-4b08-9e3a-7c15d0f2a864:0d6ee7369bd088f0ee6f912a19a6a4c5d36c1c381e91f38656a19c233dbbabb9 f2ddd6e9af311dcab8ab97ce392ba72ca35bb370cf3188b8b359a2e0b72d24f0
```

the file `shall.toml` in the same directory, a copy of the configuration at that time:

```toml
spec-version = "0.1"
groups = [["gui"], ["gui", "left"]]
labels = ["llr"]

[field.x-team]
type = "string"
default = ""
content = false
```

and the file `meta.toml`:

```toml
id = "b5636bb219d9aff4f7d674ebd04db9f38f9c5077151a637552641314a5c1434c"
name = "release-1.0"
description = "As delivered."
date = 2027-01-16T08:00:00Z
author = "Hagen <hagen@example.org>"
refs = "14f23825523c10d73c30f11ea6ed521546c7f2ea50aa5bda80551fe71631d7e2"
config = "5eb0eb30f038dd7232bf725ae51e2841657bbae34afce170404a7334ba48b727"
```

Its ID is the hash of this canonical JSON:

```json
{"author":"Hagen <hagen@example.org>","config":"5eb0eb30f038dd7232bf725ae51e2841657bbae34afce170404a7334ba48b727","date":"2027-01-16T08:00:00Z","description":"As delivered.","name":"release-1.0","refs":"14f23825523c10d73c30f11ea6ed521546c7f2ea50aa5bda80551fe71631d7e2"}
```

## Appendix B: Media types by extension

| Extension | Type |
|---|---|
| `png` | `image/png` |
| `jpg`, `jpeg` | `image/jpeg` |
| `gif` | `image/gif` |
| `webp` | `image/webp` |
| `svg` | `image/svg+xml` |
| `pdf` | `application/pdf` |
| `txt` | `text/plain` |
| `md` | `text/markdown` |
| `csv` | `text/csv` |
| `html` | `text/html` |
| `json` | `application/json` |
| `mp4` | `video/mp4` |
| `webm` | `video/webm` |
| `mp3` | `audio/mpeg` |
| `wav` | `audio/wav` |
| `xml` | `application/xml` |
| `zip` | `application/zip` |

Every other type can be given with `--type`.

## Appendix C: Open points

- Overriding author and agent
- Signed log entries for environments that need proof of who made a change
- Rules for moving a repository to a newer version of this specification
- A machine-readable set of test cases
- Repairing a merge made without `shall` that dropped the log of one side
