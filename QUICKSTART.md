<p align="center"><img src="docs/img/coa-logo.png" alt="Coa logo: a sprout above a lit root network" width="120"></p>

# Coa quick start

A few commands, on one machine, with a git repository you already have. With the commands below, the service
`memoryd` listens only on this machine. The only network connections `memoryd` and `gitexport` make are to the embedding
server you name in step 5, which has to be on this machine too, and `memorymcp` (step 6) talks to `memoryd` through a
local socket. What you connect to Coa can pass text on: an MCP tool with a hosted model passes on the notes it asks for,
and the embedding server gets your text. Building Coa (step 0) downloads the Go modules it depends on, once.

If other people have an account on this machine, read "On a machine you share" in step 2 before you start the service.

`memoryd`, and `gitexport` with `-every`, keep running until you stop them (Ctrl-C). Leave each in a terminal of its
own and type the next command in another one, in the same folder.

## 0. Build

You need Git, curl and Go 1.27 or newer (<https://go.dev/dl/>), and nothing else from Conuco:

```
git clone https://github.com/Conuco-Tech/conucos-coa.git
cd conucos-coa
mkdir -p bin && go build -o bin/ ./cmd/...
```

This makes `memoryd`, `memorymcp`, `gitexport`, `brainexport` and `memorypack` in `./bin`. Run every
command below from this folder. The `index/` folder is an optional helper written in Rust; you do not need
it (see the README).

### Or take the built programs

The [0.1.0 release](https://github.com/Conuco-Tech/conucos-coa/releases/tag/v0.1.0) has them for macOS and Linux,
each for `arm64` (Apple silicon, 64-bit ARM) and `amd64` (Intel, AMD). You then need Git, curl, awk, tar and
`shasum` or `sha256sum`, but not Go. For a Mac with Apple silicon:

```
COA=coa-0.1.0-darwin-arm64
curl -fLO https://github.com/Conuco-Tech/conucos-coa/releases/download/v0.1.0/$COA.tar.gz &&
curl -fLO https://github.com/Conuco-Tech/conucos-coa/releases/download/v0.1.0/SHA256SUMS-0.1.0 &&
awk -v f="$COA.tar.gz" '$2 == f' SHA256SUMS-0.1.0 > "$COA.sha256" && [ -s "$COA.sha256" ] &&
shasum -a 256 -c "$COA.sha256" &&
tar xzf "$COA.tar.gz" && cd "$COA"
```

It unpacks the archive only when the check says OK. If it stops without a word, the list does not name that archive:
check the first line. For another machine change the first line, for example to
`COA=coa-0.1.0-linux-amd64`; on Linux use `sha256sum -c` in place of `shasum -a 256 -c`.

The Mac programs are not signed with an Apple developer certificate. When you download the archive with a browser,
macOS marks it and can refuse to run the programs. Building them yourself, as above, avoids that.

## No notes yet? Start here

`examples/starter-notes/` holds eleven short Markdown notes for a made-up neighborhood tool library. One script
exports them, starts the service on this machine, asks one question for each of Coa's three jobs, prints the answers
with their sources and stops the service again. It needs `curl` and the source folder from
`git clone` above, since the release archives do not hold `examples/`. See the commands first, then run them:

```
./examples/try-starter-notes.sh --dry-run
./examples/try-starter-notes.sh
```

- **Fact:** how long can a member keep a tool? You get the current note, and not the older one it replaced.
- **Rules:** every standing rule in force, word for word.
- **Linked notes:** when can the band saw be lent again? The answer follows links from the band saw note to the repair
  job and the person who does it.

Next, swap in your own notes: `examples/starter-notes/README.md` has the steps, and `TEMPLATE.md` beside it is a blank
note with every field explained. When you connect your AI app (step 6), have it load only the standing rules in full
and search for everything else: rules must always hold, while other notes cost reading space until a question needs them.

**Keep a person in the loop.** Do not let an AI that reads web pages write straight into your notes folder. Every new
note gets a person's review first.

## 1. Publish a repository

```
mkdir -p ~/coa/pub && chmod 700 ~/coa &&
./bin/gitexport -repo /path/to/your/repo -rev main -out-dir ~/coa/pub -publish -class internal
```

If your branch has another name, such as `master`, use that name after `-rev` here and in steps 4 and 5
(`git -C /path/to/your/repo branch --show-current` prints it).

This reads the commit `main` points at (never your uncommitted files) and writes `git-<commit>.jsonl` and
`current.json` into `~/coa/pub`. `-class` is `open`, `internal` or `unknown`; unknown is the strictest and is
the default.

## 2. Start the service

```
./bin/memoryd -current ~/coa/pub/current.json -addr 127.0.0.1:8765 -max-audience internal
```

If it says the address is already in use, another program has port 8765. Write another number, such as 8766,
in place of 8765 in every command. Leave the embedding server's port in step 5 (11434) as it is.

### On a machine you share

Any user of the machine can ask Coa at an address, and can see the text of a command while it runs. Use a socket in a
folder of your own instead, from the start:

```
mkdir -p ~/coa/run && chmod 700 ~/coa/run
./bin/memoryd -current ~/coa/pub/current.json -socket ~/coa/run/coa.sock -max-audience internal
```

Ask it like this. The question goes in through standard input, so other users do not see it in the list of running
commands:

```
curl --unix-socket ~/coa/run/coa.sock -sS -X POST http://coa/v1/recall -d @- <<'END'
{"caller":"me","audience":"internal","intent":"fact","text":"how do I restart the feed job","budget_tokens":1500}
END
```

In every command below, write `-socket ~/coa/run/coa.sock` in place of `-addr 127.0.0.1:8765`,
`--unix-socket ~/coa/run/coa.sock` in place of `--noproxy 127.0.0.1`, and `http://coa` in place of
`http://127.0.0.1:8765`.

The socket does not protect the embedding server of step 5. That server gets the text of your notes and your questions,
and other users may be able to reach it. Find out who runs it and what it does with the text before you turn step 5 on.

Your shell can keep what you type, the question included, in its history file. For a question that should not be kept,
type the `curl` line up to `-d @-` without the `<<'END'`, press Enter, then type the JSON line, press Enter and end with
Ctrl-D.

## 3. Ask

```
curl --noproxy 127.0.0.1 -sS -X POST http://127.0.0.1:8765/v1/recall -d @- <<'END'
{"caller":"me","audience":"internal","intent":"fact","text":"how do I restart the feed job","budget_tokens":1500}
END
```

`--noproxy` keeps the question on this machine also when your terminal is set up to use a proxy.

The answer lists the items found, each with its id, source (`repo@commit:path`), text and token count, and
names the version it came from. `GET /v1/status` shows which version is being served.

This is a keyword search: it needs a word the question and the note share. "Can a customer get their money
back" does not find a note that only says "refund". Ask with the words the note would use, or add step 5.

## 4. Keep it current

```
./bin/gitexport -repo /path/to/your/repo -rev main -out-dir ~/coa/pub -publish -class internal -every 5s
```

Every 5 seconds this looks at `main`. When it has moved, the newest commit is published and the running service swaps
to it without a restart. Of several commits made between two looks, only the last is published.

## 5. Add meaning search (optional)

Without this step Coa searches by keyword: it finds a note that shares words with the question. With it, Coa
can also find notes that use other words. What it finds depends on the model and on your notes.

You need an embedding server on the same machine that speaks `POST /v1/embeddings`. [Ollama](https://ollama.com)
is one free choice. Install it, start it, and fetch the model once (about 620 MB):

```
ollama pull embeddinggemma
```

That server receives the text of the files you publish (of each piece its title, up to 2,000 characters
of its text and the prefix that the model wants) and the questions you ask with meaning search on, a rules `task` included. Treat both as disclosed to it: Coa cannot see what it
does with the text. For private material use a server and a model that run entirely on this machine.

Then stop the service and any running `gitexport` from the steps above, and start **both** again with the same
two settings. In two terminals:

```
./bin/gitexport -repo /path/to/your/repo -rev main -out-dir ~/coa/pub -publish -class internal -every 5s \
  -embed-url http://127.0.0.1:11434 -embed-model embeddinggemma
```

```
./bin/memoryd -current ~/coa/pub/current.json -addr 127.0.0.1:8765 -max-audience internal \
  -embed-url http://127.0.0.1:11434 -embed-model embeddinggemma
```

`gitexport` should say `vectors for all`, and an answer that used meaning says `"meaning":true`. If the
embedding server stops, `memoryd` keeps answering by keyword and logs it. For another server, give its address
and model name instead.

`gitexport` then writes a vector file beside each export. It keeps the vectors it has, so on the next export it sends
only text that is new or changed. `memoryd` has each question embedded itself. The address must start with `http://`
and name a loopback IP address in numbers and a port, with no path after it: `localhost` and `https` are refused. The
default prefixes suit EmbeddingGemma; for another model set `-embed-doc-prefix` on `gitexport` and
`-embed-query-prefix` on `memoryd`. If its vectors do not have 768 numbers, name their size with `-dim` on both
programs.

## 6. Use it from an MCP tool

Stop any service from steps 2 or 5 first, or it goes on answering where it is. Then start it on a socket and point the
MCP front at it; if you did step 5, give `memoryd` here every embedding setting you gave it there (`-embed-url`,
`-embed-model` and, for another model, `-embed-query-prefix` and `-dim`), or it answers by keyword only. The socket's
folder must belong to you alone (mode 0700), or the service refuses to start. Keep the socket's full path short: macOS
allows about 100 bytes for it, so a folder in your home is a better place than a deep temporary folder:

```
mkdir -p ~/coa/run && chmod 700 ~/coa/run
./bin/memoryd -current ~/coa/pub/current.json -socket ~/coa/run/coa.sock -max-audience internal
```

Leave that running. Do not start `memorymcp` yourself: your MCP tool starts it, as a command that talks over
standard input and output, and run by hand it only waits. For Claude Code, one line in a
terminal, typed in Coa's folder, sets it up for all your projects:

```
claude mcp add --scope user coa -- "$PWD/bin/memorymcp" -socket "$HOME/coa/run/coa.sock" -audience internal
```

Many other tools take the same in a settings file, with full paths in place of `~`:

```
{
  "mcpServers": {
    "coa": {
      "command": "/full/path/to/bin/memorymcp",
      "args": ["-socket", "/full/home/path/coa/run/coa.sock", "-audience", "internal"]
    }
  }
}
```

The model gets a `recall` tool and a `load_rules` tool. `load_rules` must be called with `model_build`, any
short name for the model that is asking (it is written to the load log); without it the call is refused.
The arguments of these two tools cannot change the audience. That is no wall around the service: an agent that can run
commands on your machine can reach the socket itself and ask with another audience, up to the service's `-max-audience`.
Give the service no more than such an agent may see.

With `--scope user` the tool is there in every project you open with Claude Code, so a session in another project can ask
for this repository's internal notes too. Leave `--scope user` out to add it only for the folder you are in; then
type the command in that project's folder, with the full path of `memorymcp` in place of `$PWD/bin/memorymcp`.

## 7. Smaller answers (optional)

Stop the service from step 6 first, since only one can hold the socket, and start it again with `-tuned`:

```
./bin/memoryd -current ~/coa/pub/current.json -socket ~/coa/run/coa.sock -max-audience internal -tuned
```

Your MCP tool starts `memorymcp`, so give it the flag there: add `"-tuned"` to its `args`, or for Claude Code:

```
claude mcp remove --scope user coa
claude mcp add --scope user coa -- "$PWD/bin/memorymcp" -socket "$HOME/coa/run/coa.sock" -audience internal -tuned
```

These two lines are for a setup with `--scope user`. If you added Coa for one project only, do not use them: they would
set it up for all your projects. Type these in that project's folder instead, with the full path of `memorymcp`:

```
claude mcp remove --scope local coa
claude mcp add --scope local coa -- /full/path/to/bin/memorymcp -socket "$HOME/coa/run/coa.sock" -audience internal -tuned
```

Each program logs what `-tuned` set, and a setting you name yourself wins. Over HTTP, send `"cut": 0.95`,
`"linked_cut": 0.8` and the budget with each fact recall. The README says what these settings were measured to do
and where that measurement ends. Leave the flag out to go back to the defaults. For meaning search, give
`memoryd` all its embedding settings from step 5 here too.

## 8. Stopping and the meter file

Stop the service with a terminate signal: it finishes the calls in flight (up to 10 seconds) and then ends.
With `-meter FILE` it writes one line per call; to rotate, rename the file and send the hangup signal.

## Rules (CAG)

Rules come from a shelf of your own notes, not from arbitrary repositories: a file in a repository cannot
declare itself a rule. The service of step 2 serves your repository, so it has no rules to give. Build a record from
your notes with `brainexport` and start a service on it: both commands are in the next section, "Notes, rules and
links". Do not start it on the socket of step 6: every tool already set up on that socket would then get these notes.
On a machine you share, use a socket of its own, as that section shows. With that service running, ask in another terminal:

```
curl --noproxy 127.0.0.1 -sS -X POST http://127.0.0.1:8765/v1/rules -d @- <<'END'
{"caller":"me","audience":"internal","model_build":"any","budget_tokens":20000}
END
```

Add `"task":"what the job is"` to get a part of the pack: every guardrail in force that the caller may see, the rules
you name in `"always"`, and the rules closest to the task that fit the budget. The answer lists the ids it left out.

The other way is `gitexport -notes`, for a repository you trust to declare rules. Give it an output folder of its own, and
stop any service that still runs on this port first:

```
mkdir -p ~/coa/rules
./bin/gitexport -repo /path/to/your/notes-repo -rev main -notes -out-dir ~/coa/rules -publish -class internal
./bin/memoryd -current ~/coa/rules/current.json -addr 127.0.0.1:8765 -max-audience internal
```

If an ordinary `gitexport` publishes into the same folder, its next
export replaces the one with the rules, and they are gone from the answers.

## Notes, rules and links (KAG)

`brainexport` turns a folder of Markdown notes into a record. Each note starts with front matter: `id`,
`title`, `status` (`active`, `superseded`, ...), `created`, `source` (where the note comes from, shown with
every answer), `source_class` (`open` or `internal`; left out, the note counts as unknown, the strictest),
and for a rule `kind: standing-rule` or for a lesson `type: lesson`. Links come from `related:` and
`supersedes:` in the front matter and from `[[note-id]]` in the text.

Stop any service that still runs on this port first, or the question goes to that one. On a machine you share, make the
changes named in step 2 here and in the rules section too, but with a socket of its own, `~/coa/run/notes.sock` in place of
`~/coa/run/coa.sock`, in the service and in every `curl` that asks it. A tool set up in step 6 goes on using `coa.sock`; on
that socket it would get these notes without any change to its settings.

Then, in one terminal:

```
./bin/brainexport -out ~/coa/notes.jsonl /path/to/your/notes
./bin/memoryd -items ~/coa/notes.jsonl -generation notes-1 -links-ready -addr 127.0.0.1:8765 -max-audience internal
```

and in another:

```
curl --noproxy 127.0.0.1 -sS -X POST http://127.0.0.1:8765/v1/recall -d @- <<'END'
{"caller":"me","audience":"internal","intent":"multi_hop","text":"how do I restart the feed job","budget_tokens":1500}
END
```

This service serves the notes; the one of steps 2 to 7 serves the repository.

`-generation` names this version of the record in every answer; without it the answers say "unknown".

A linked answer starts from the notes that match the question and follows their links; each item names the
path that reached it (route `WALK`). If search already found every linked note, there is nothing further to
reach, and the answer comes from search and says `"fell_back": true`. You may see this with a small collection. The flag
alone does not say whether a link is right or broken: to check one, ask with words that only the first of the two notes
has, and look for the second with the route `WALK`. Without `-links-ready` a `multi_hop` request is always answered by search. `testdata/sample.jsonl`, in the source
repository and not in the archives, is a small record with rules, links and a superseded note that you can serve with
`-items` to try each kind of call.

With `gitexport -notes`, `-class` is the most open class a note may have. A note's own `source_class` is used
when it is stricter; a note that declares a more open class is taken under the `-class` value, and a note that
declares none counts as unknown, the strictest.

## Safety notes

- Keep the service on loopback or a socket. `-allow-remote` serves the public audience only.
- The git reader runs Git with hooks, the file monitor, transports and lazy fetching switched off, so that reading a
  repository starts none of these and contacts no remote. Object text that a partial clone lacks is an error, not a download.
- Stored text is data. In the MCP front every line of stored text is marked with `> ` so that a model can tell it from
  the service's own words. A note can still mislead a model, so publish only sources you trust.
