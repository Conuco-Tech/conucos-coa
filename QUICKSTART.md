<p align="center"><img src="docs/img/coa-logo.png" alt="Coa logo: a sprout above a lit root network" width="120"></p>

# Coa quick start

Five minutes, on one machine, with a git repository you already have. Running Coa sends nothing off the
machine. Building it (step 0) downloads the Go modules it depends on, once.

`memoryd` keeps running until you stop it, so where a block below starts the service and then runs another
command, use a second terminal for the second command.

## 0. Build

You need Git and Go 1.27 or newer (<https://go.dev/dl/>), and nothing else from Conuco:

```
git clone https://github.com/Conuco-Tech/conucos-coa.git
cd conucos-coa
mkdir -p bin && go build -o bin/ ./cmd/...
```

This makes `memoryd`, `memorymcp`, `gitexport`, `brainexport` and `memorypack` in `./bin`. Run every
command below from this folder. The `index/` folder is an optional helper written in Rust; you do not need
it (see the README).

## No notes yet? Start here

`examples/starter-notes/` holds eleven short Markdown notes for a made-up neighborhood tool library. One script
exports them, starts the service on this machine, asks one question for each of Coa's three jobs, prints the answers
with their sources and stops the service again. It needs `curl`. See the commands first, then run them:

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
mkdir -p ~/coa/pub
./bin/gitexport -repo /path/to/your/repo -rev main -out-dir ~/coa/pub -publish -class internal
```

This reads the commit `main` points at (never your uncommitted files) and writes `git-<commit>.jsonl` and
`current.json` into `~/coa/pub`. `-class` is `open`, `internal` or `unknown`; unknown is the strictest and is
the default.

## 2. Start the service

```
./bin/memoryd -current ~/coa/pub/current.json -addr 127.0.0.1:8765 -max-audience internal
```

## 3. Ask

```
curl -s -X POST http://127.0.0.1:8765/v1/recall \
  -d '{"caller":"me","audience":"internal","intent":"fact","text":"how do I restart the feed job","budget_tokens":1500}'
```

The answer lists the items found, each with its id, source (`repo@commit:path`), text and token count, and
names the version it came from. `GET /v1/status` shows which version is being served.

## 4. Keep it current

```
./bin/gitexport -repo /path/to/your/repo -rev main -out-dir ~/coa/pub -publish -class internal -every 5s
```

Every new commit on `main` is published and the running service swaps to it without a restart.

## 5. Add meaning search (optional)

Without this step Coa searches by keyword: it finds a note that shares words with the question. With it, Coa
also finds a note that says the same thing in other words.

You need an embedding server on the same machine that speaks `POST /v1/embeddings`. [Ollama](https://ollama.com)
is one free choice. Install it, start it, and fetch the model once (about 620 MB):

```
ollama pull embeddinggemma
```

The text of your repository and every question you ask are sent to that server. Coa only connects to this
machine, but it cannot see what the server does with the text. For private material use a server and a model
that run entirely on this machine.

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

`gitexport` then writes a vector file beside each export and sends only new or changed text to the embedder.
`memoryd` embeds each question itself. The address must be a loopback IP address written as numbers. The
default prefixes suit EmbeddingGemma; for another model set `-embed-doc-prefix` and `-embed-query-prefix`.

## 6. Use it from an MCP tool

Start the service on a socket and point the MCP front at it. The socket's folder must belong to you alone
(mode 0700), or the service refuses to start. Keep the socket's full path short: macOS allows about 100
bytes for it, so a folder in your home is a better place than a deep temporary folder:

```
mkdir -m 700 -p ~/coa/run
./bin/memoryd -current ~/coa/pub/current.json -socket ~/coa/run/coa.sock -max-audience internal
./bin/memorymcp -socket ~/coa/run/coa.sock -audience internal
```

Your MCP tool starts `memorymcp` itself, as a command that talks over standard input and output. In the
tool's MCP server settings give the command and its arguments, for example:

```
{"command": "/full/path/to/bin/memorymcp", "args": ["-socket", "/full/home/path/coa/run/coa.sock", "-audience", "internal"]}
```

The model gets a `recall` tool and a `load_rules` tool. `load_rules` must be called with `model_build`, any
short name for the model that is asking (it is written to the load log); without it the call is refused.
The model cannot change its own audience.

## 7. Smaller answers (optional)

```
./bin/memoryd -current ~/coa/pub/current.json -socket ~/coa/run/coa.sock -max-audience internal -tuned
./bin/memorymcp -socket ~/coa/run/coa.sock -audience internal -tuned
```

Each program logs what `-tuned` set, and a setting you name yourself wins. Over HTTP, send `"cut": 0.95`,
`"linked_cut": 0.8` and the budget with each fact recall. The README says what these settings were measured to do
and where that measurement ends. Leave the flag out to go back to the defaults. For meaning search, add the two
`-embed-` settings from step 5 to `memoryd` here too.

## 8. Stopping and the meter file

Stop the service with a terminate signal: it finishes the calls in flight (up to 10 seconds) and then ends.
With `-meter FILE` it writes one line per call; to rotate, rename the file and send the hangup signal.

## Rules (CAG)

Rules come from a shelf of your own notes, not from arbitrary repositories: a file in a repository cannot
declare itself a rule. Use `gitexport -notes` only on a repository you trust to declare rules, or build the
record with `brainexport`. Then:

```
curl -s -X POST http://127.0.0.1:8765/v1/rules -d '{"caller":"me","audience":"internal","model_build":"any","budget_tokens":20000}'
```

Add `"task":"what the job is"` to get a part of the pack: every guardrail in force that the caller may see, the rules
you name in `"always"`, and the rules closest to the task that fit the budget. The answer lists the ids it left out.

## Notes, rules and links (KAG)

`brainexport` turns a folder of Markdown notes into a record. Each note starts with front matter: `id`,
`title`, `status` (`active`, `superseded`, ...), `created`, `source` (where the note comes from, shown with
every answer), `source_class` (`open` or `internal`; left out, the note counts as unknown, the strictest),
and for a rule `kind: standing-rule` or for a lesson `type: lesson`. Links come from `related:` and
`supersedes:` in the front matter and from `[[note-id]]` in the text.

```
./bin/brainexport -out ~/coa/notes.jsonl /path/to/your/notes
./bin/memoryd -items ~/coa/notes.jsonl -generation notes-1 -links-ready -addr 127.0.0.1:8765 -max-audience internal
curl -s -X POST http://127.0.0.1:8765/v1/recall \
  -d '{"caller":"me","audience":"internal","intent":"multi_hop","text":"how do I restart the feed job","budget_tokens":1500}'
```

`-generation` names this version of the record in every answer; without it the answers say "unknown".

A linked answer starts from the notes that match the question and follows their links; each item names the
path that reached it (route `WALK`). If search already found every linked note, there is nothing further to
reach, and the answer comes from search and says `"fell_back": true`. That is the same notes by another
route, not a broken link; you will see it on a very small notes folder. Without `-links-ready` a `multi_hop`
request is always answered by search. `testdata/sample.jsonl` is a small record with rules, links and a
superseded note that you can serve with `-items` to try each kind of call.

With `gitexport -notes`, `-class` is the most open class a note may have. A note's own `source_class` is used
when it is stricter; a note that declares a more open class is taken under the `-class` value, and a note that
declares none counts as unknown, the strictest.

## Safety notes

- Keep the service on loopback or a socket. `-allow-remote` serves the public audience only.
- The git reader never runs a program named by the repository and never contacts a remote.
- Stored text is data. In the MCP front every line of stored text is marked with `> ` so it cannot pass for
  the service's own words.
