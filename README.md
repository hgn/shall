# Shall

An open standard for requirements in a world where AI does the building.

AI agents write more and more of our code. They are fast, they do not get tired, and they build
whatever you ask for. So the hard question is no longer how to build something. It is what
was wanted in the first place, and whether that still holds today.

Shall gives this knowledge a home: every requirement gets a permanent ID, a version and a history,
in plain files in a Git repository. People can read it, agents can work with it, and code and tests
can point to it.

## The problem

You ask an agent for a heating control that turns on below 5 °C. It writes the code and a test. A
week later somebody decides that 6 °C is safer. Where does this go?

- **Into the prompt?** It is gone when the session ends.
- **Into a ticket or a document?** The next agent does not read it, or reads three versions of it.
- **Into the code?** Then nobody knows if the 6 was a decision or a guess.

And whichever you choose, nothing tells you that last week's code and its test were made for a
decision that no longer counts.

This is not new. But when people wrote the code, they carried the missing knowledge in their heads.
An agent has no such memory. It fills the gap with an assumption, silently, and the next agent makes
a different one.

## How Shall solves it

Write down what has to hold, and why:

```
$ shall new --text "Below 5 °C room temperature the heating turns on." -m "Pipes must not freeze"
req-pqgkksgh:2a74
```

That is an ID and a version. Code and tests refer to both:

```python
# Checks req-pqgkksgh:2a74
def test_heating_turns_on(): ...
```

Then the decision changes:

```
$ shall modify req-pqgkksgh --text "Below 6 °C room temperature the heating turns on." \
    -m "Leave room for the sensor error"
```

The ID stays, the version is a new one. Now anybody can ask if a test is still up to date, a person,
an agent or the CI:

```
$ shall outdated req-pqgkksgh:2a74
req-pqgkksgh:2a74  changed  -> 3755  "Leave room for the sensor error"
```

The test is found, together with the reason. That is the core of Shall. (IDs and versions are
shortened here, a reference in code has the complete ones.)

## Assumptions

Some things have to be true although nobody in the project can control them: "The hospital network
reaches every room." If that is wrong, the product is not broken, but its requirements have to be
reconsidered. Write such things down as well, with the label `assumption`:

```
$ shall new --text "The hospital network reaches every room." --labels assumption \
    -m "The app loads every record from the server"
$ shall link req-mvkmtvwn depends-on req-pmnxzwrq -m "Needs the network"
```

| You want to | Command |
|---|---|
| see all assumptions, for example before a release | `shall list --labels assumption` |
| confirm one | `shall modify <id> --status active --rationale "Confirmed by ..." -m "..."` |
| change one | `shall modify <id> --text "..." -m "..."` |
| end one that is wrong | `shall modify <id> --status retired -m "..."` |

If an assumption changes or ends, `shall` names the requirements that depend on it. Nobody has to
use assumptions. Who does not want them removes the label and the term:

```
$ shall label remove assumption -m "..."
$ shall term remove assumption -m "..."
```

## Why not just files in the repository?

For twenty requirements, a Markdown file next to the code is fine. It stops working when the project
grows:

| You want to | With files in the repo | With Shall |
|---|---|---|
| know what applied to release 1.0 | dig through old commits | take a snapshot, list it, compare it with today |
| point to one requirement | use a heading that somebody will rename | use an ID and a version that never change |
| see what a change affects | search, and hope | follow the links, and ask `shall outdated` |
| let many agents work on it | everyone edits the text in their own way | every change goes through the same checks and has a reason |
| build a system out of products | copy the text | refer to the requirements of each product |

Shall stores plain files in Git, too. What makes the difference is the interface in front of them.
It is thin, just a few commands, but exactly defined, and it is the same for people, agents and
programs. The [guide](guide.md) explains all of it.

## One job, done well

Shall manages requirements, the links between them and the terms they use. Nothing else: no tasks,
no test results, no project plan. That is a deliberate cut. Other tools do these things better, and
all they need from Shall is a reliable reference.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="images/one-job-dark.svg">
  <img src="images/one-job-light.svg" alt="Tasks, code, tests and reports refer to a requirement by ID and version. Shall manages requirements, links and terms, stored in Git.">
</picture>

One tool can turn requirements into tasks, another one can track which of them are tested. Shall
does not have to know about either. An `AGENTS.md` fits in as well: it says how to work in a
repository, Shall says what has to hold.

It works the same way across products. Every product keeps its own requirements in its own
repository. A system built from them refers to exactly the state it uses, and can be part of a
bigger system itself.

## Who it is for

- **Teams that build with AI agents** and want decisions to survive the session they were made in.
- **Projects that have to show where something comes from,** for example in aviation, automotive or
  medical technology. Who changed what, when and why is part of every requirement.
- **Tool makers** who need a stable way to refer to a requirement from a test system, an issue
  tracker or a prover.

For a script that you write on a weekend, a good prompt is enough. Shall pays off as soon as
something is supposed to live longer, or when more than one person or agent works on it.

## Principles

- **AI first, readable for people.** Every command has an exact JSON interface for agents and short
  text for you.
- **No silent rot.** If something changes, whatever builds on it can be found.
- **Deterministic.** The same state always gives the same answer. There is no model inside.
- **Made for many.** Ten colleagues and twenty AI agents can write and refine requirements at the
  same time. Everyone works on their own copy, `shall sync` brings the changes together, and only if
  two of them changed the same requirement, someone has to decide. Every change says who made it.
- **Git is the database.** There is no infrastructure to set up, because every company already has
  Git. Who may read and write is solved with it as well: the accounts, keys and permissions that
  protect your code protect your requirements too. You do not have to know Git to use Shall.
- **Open.** Not tied to a vendor, a model or a programming language.

## Why a standard and not just a tool

Requirements live longer than tools. So what counts here is not a program but a precise description
that anybody can implement:

| Repository | What it is |
|---|---|
| [shall-requirements](https://github.com/hgn/shall-requirements) | **The standard.** More than 500 requirements, managed with Shall itself |
| [shall-tests](https://github.com/hgn/shall-tests) | More than 200 test cases for any implementation, in any language |
| [shall-go](https://github.com/hgn/shall-go) | An implementation in Go, for Linux, macOS and Windows |

We took our own medicine: `shall-go` was written by an AI agent that knew only these requirements
and the test cases, not the [pilot][] we had tried our ideas with. Whenever it had to ask, the
requirements had a gap, and the gap was closed there first.

[pilot]: https://github.com/hgn/shall/tree/78de2add5dcc538ca06a9d93a2b44f846cec63b6d93a9a5a5b3d7bf945a08324

## Get started

You need Git and the program `shall`. There is a [download][] for Linux, macOS and Windows, or you
build it yourself with [Go](https://go.dev/dl/):

[download]: https://github.com/hgn/shall-go/releases/latest

```
$ go install github.com/hgn/shall-go/cmd/shall@latest
```

Then create a repository for your requirements:

```
$ shall init my-requirements
```

Finally tell your agent about it, with one line in `AGENTS.md`:

> Run `shall prime` before you work with requirements, and again after your context was compacted.

`shall prime` explains the rules, the commands and your repository to the agent. From there on you
can just talk to it: "The heating has to turn on below 6 °C. Record that, and find the tests that
are affected."

## Status

Shall is young. The core works and is used for its own development, but details still change, and
there is no stable version yet. It is a good time to have a say: if something is missing, unclear or
does not fit your project, please [open an issue](https://github.com/hgn/shall/issues).

## License

Do whatever you want with it, nobody has to be named. Everything here is in the public domain
([CC0 1.0](LICENSE)).
