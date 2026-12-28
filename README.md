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

Around it there is a bit more: links between requirements, so that you see what else is affected by
a change. Snapshots of everything that applied to a release. A glossary, so that an agent does not
have to guess what your words mean. And connections between repositories, for systems built from
several products. The [guide](guide.md) explains all of it.

## Who it is for

- **Teams that build with AI agents** and want decisions to survive the session they were made in.
- **Projects that have to show where something comes from,** for example in aviation, automotive or
  medical technology. Who changed what, when and why is part of every requirement.
- **Tool makers** who need a stable way to refer to a requirement from a test system, an issue
  tracker or a prover.

For a script that you write on a weekend, a good prompt is enough. Shall pays off as soon as
something is supposed to live longer, or when more than one person or agent works on it.

## How it fits in

Shall does one job: it knows requirements and how they are connected. It does not replace the tools
around it.

| You have | It answers | Shall adds |
|---|---|---|
| `AGENTS.md` | How do I work in this repository? | What has to hold? |
| Issue tracker | What is to be done next? | What applies once it is done, and why? |
| Tests | Does the code do this? | Is this still what we want? |
| Requirements in documents | What did we agree on? | Versions, history and references a machine can check |

## Principles

- **AI first, readable for people.** Every command has an exact JSON interface for agents and short
  text for you.
- **No silent rot.** If something changes, whatever builds on it can be found.
- **Deterministic.** The same state always gives the same answer. There is no model inside.
- **Only Git.** No server, no database, no account.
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
and the test cases, not our earlier pilot. Whenever it had to ask, the requirements had a gap, and
the gap was closed there first.

## Get started

You need Git and, until there is a first release, [Go](https://go.dev/dl/):

```
$ go install github.com/hgn/shall-go/cmd/shall@latest
$ shall init my-requirements
```

Then tell your agent about it, with one line in `AGENTS.md`:

> Run `shall prime` before you work with requirements, and again after your context was compacted.

`shall prime` explains the rules, the commands and your repository to the agent. From there on you
can just talk to it: "The heating has to turn on below 6 °C. Record that, and find the tests that
are affected."

## Status

Shall is young. The core works and is used for its own development, but details still change, and
there is no stable version yet. It is a good time to have a say: if something is missing, unclear or
does not fit your project, please [open an issue](https://github.com/hgn/shall/issues).

The Go code in this repository is an early pilot and will be removed. Please use `shall-go`.

## License

Do whatever you want with it, nobody has to be named. The texts are in the public domain
([CC0 1.0](LICENSE-CC0)), the code is under the [BSD Zero Clause License](LICENSE).
