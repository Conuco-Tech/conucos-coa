<p align="center"><img src="docs/img/coa-banner.webp" alt="Conuco's Coa helps you dig for the right answer. A local memory layer for AI agents and tools. Beside the words, a sprout above lit roots inside a white ring." width="100%"></p>

# Coa

**Conuco's Coa helps you dig for the right answer.** Coa is a Conuco product.

Coa is a memory layer for AI agents and tools. It sits between your knowledge and whatever model or tool you
use, and answers three kinds of question from one small service:

| Call | What it is for | Family |
|---|---|---|
| `POST /v1/recall` with intent `fact` or `history` | Find the few notes that match a question: keyword search, fused with meaning search when you connect an embedding server | RAG |
| `POST /v1/rules` | Load the standing rules: complete and identical every time, or the part that fits a named task | CAG |
| `POST /v1/recall` with intent `multi_hop` | Follow the links between notes when no single note holds the answer | KAG |

<table>
<tr>
<td width="33%" align="center"><img src="docs/img/call-find.webp" width="220" alt="Blue roots reach many notes and one of them lights up"><br><b>Find</b><br>The few notes that match a question</td>
<td width="33%" align="center"><img src="docs/img/call-load.webp" width="220" alt="Gold roots hold a full set of notes, all lit"><br><b>Load</b><br>The standing rules, all of them or the part for a named task</td>
<td width="33%" align="center"><img src="docs/img/call-follow.webp" width="220" alt="A green root runs from one note to the next"><br><b>Follow</b><br>The links from one note to the next</td>
</tr>
</table>

Recall stays inside a token budget you set, so the model reads less. A rules pack is never cut: if it is too large, the call fails and says its size.

Coa runs on its own. It needs no other Conuco product, no account and no model of its own; any tool that can
send an HTTP request or use an MCP server can ask it.

## What it does

- **One service, three kinds of retrieval.** A fixed router picks the path from the intent you send. No model
  runs inside Coa, so the same question on the same record gives the same answer.
- **Your knowledge stays where it is.** Coa reads a JSON Lines export, a SQLite file, a Postgres schema
  (read-only) or a local git repository. It never writes to your source.
- **Reads git.** Point it at a repository and a commit. The commit id is the version of the record, so "what
  did we know at this commit" has one exact answer.
- **Live update.** Publish a new version and the running service swaps to it with no restart. A broken update
  is refused and the old version keeps serving.
- **The record decides what is current.** A superseded or retired note is never served as current. Age does
  not move a note's rank unless you turn that on (`memoryd -age-ranking`).
- **Audience limits.** Every item is public, partner or internal. A caller never sees, and is never ranked
  against, items above its audience.
- **Local by default.** Loopback or an owner-only Unix socket. Question and note text are embedded only by a
  server on the same machine. No account, no key, no outbound call.
- **Works with any tool.** Plain HTTP and JSON, plus an MCP front (`memorymcp`) for tools that speak MCP.

## The rule Coa is built on

Your record is the source of truth and Coa is only the tool that digs in it. Coa does not create knowledge,
does not rewrite it, and decides nothing about which card is current: it follows the record's own status and
supersede marks. `SOURCE-OF-TRUTH.md` in this package states the rule and lists, point by point, where this
version keeps it and where it does not yet.

## The programs

| Program | Purpose |
|---|---|
| `memoryd` | The service |
| `memorymcp` | MCP front over stdio, talks to the service's socket |
| `gitexport` | Reads a local git repository at a commit and publishes it to a running service |
| `brainexport` | Turns a folder of Markdown notes with front matter into a record |
| `memorypack` | Packs a record and its vectors into a SQLite or Postgres store |

Each builds to a single file with no runtime to install (`QUICKSTART.md`, step 0). If a release archive is
published, it carries them built, with `MANIFEST.txt` listing every file's SHA-256 and the archive's own hash in `SHA256SUMS`.

Start with `QUICKSTART.md`. The full call contract is `CONTRACT.md`.

## Version

This is version 0.1.0, the first public release. Builds made before it were never published; compared with
them it keeps a note's sections after "Sources", marks a note it had to cut, follows a new note's
`supersedes` field, and ranks by relevance alone unless you turn age ranking on.

## The optional index process

`index/` holds `memory-index`, a small Rust program (standard library only) that scans the vectors for the
service over a Unix socket (`memoryd -index-socket`). It is optional and changes no answer; it only speeds
up the vector scan. Build it with `cargo build --release` in `index/` if you want it.

## Smaller answers: the tuned settings

One flag on each program turns on the settings we measured best on our own notes:

```
./bin/memoryd ... -links-ready -tuned
./bin/memorymcp ... -tuned
```

Use it on both, and when you update Coa restart the service before the front. Each program logs what the flag set. A
setting you name yourself on the command line always wins. Without the flag the plain defaults apply. The set is:

- `memoryd`: `-keyword-share 0.1`, `-exact-id`, and for linked questions `-walk-inbound -walk-linked-first -walk-lead 2
  -walk-by-question`. `-linked-cut-by-meaning` lets `-linked-cut` below act on answers found by meaning too.
- `memorymcp`: `-cut 0.95` (a `fact` answer ends before the first note that ranks below 95% of the first note's rank;
  other intents are not cut), `-linked-cut 0.8` (works only with `-cut`: after it, up to two more notes that are linked
  to one in the answer come along if they rank at least 80% of the first and fit the budget), `-fact-budget 2000`,
  `-linked-budget 2000`. If you set `-max-budget` below 2,000, set these two budgets as well, or the front refuses to
  start. Over plain HTTP, send `cut`, `linked_cut` and
  `budget_tokens` with each recall yourself.

| Settings | Right note first | Right note found | Tokens per question | Median time |
|---|---|---|---|---|
| Defaults (share 0.3, budget 1,000) | 282 of 300 | 286 of 300 | 681 | 17 ms |
| Tuned (share 0.1, budget 2,000, cut 0.95) | 297 of 300 | 299 of 300 | 523 | 17 ms |

How this was measured, and what it does not show. These are our own in-house numbers, not checked by anyone outside
Conuco: one run on 2026-12-24 on one Apple silicon machine, over 3,218 of our own notes. The questions were written and
checked by AI models, not by people. 188 of the 300 ask about notes that earlier question sets had also asked about,
some of them sets these settings were chosen on; on the 112 others the tuned settings put the right note first for
111. So read the table as "it works on our notes", not as a blind result. Times include embedding the question on the
same machine. The run used the build before `-tuned`, `-exact-id` and the newer options existed, with the same
values set by hand; the later changes were checked to leave answers unchanged while the new options are off, and
`-exact-id` changed none of 550 check questions. The run did not have `-linked-cut` either; a later check of that setting
alone follows.

The same work measured what the table does not show:
- Linked notes (`multi_hop`), 100 questions with one right note that has links, nearly all on notes used before: the
  right note in the first five and a linked note beside it for 74 with the tuned settings and 14 with the defaults. Of
  60 questions that need two linked notes, both came back for 25 (defaults 17).
- `-linked-cut 0.8` in `fact` answers, checked on 2026-12-25 on the same 3,218 notes with cut 0.95 and budget 2,000, on
  questions used before. It is a tuning result, not an independent held-out evaluation. Of the 60 questions that need
  two linked notes both came back for 25, without it for 9. On the 300 questions of the table a right note came back for
  299 either way and tokens per question went from 524 to 554 (5.7% more); on 100 other one-note questions they went
  from 524 to 617 (17.7% more), a right note for 99 of them either way.
- Questions the notes cannot answer: Coa returned its nearest notes for all 50 such questions. It does not say
  "nothing found" when something merely similar exists. Tell your model that an answer is reference material that may
  not fit the question.
- Rules: a rules load returned all 97 rules of our record word for word, about 18,700 tokens, in under a millisecond
  once warm.

### More options, all off by default

- `memoryd -walk-fill` passes over a linked note that does not fit the budget and takes later ones: fuller answers,
  more tokens (17 to 19% more in our check).
- `memoryd -weak-below 0.34` adds `weak_match: true` to an answer whose best meaning score is below 0.34; the MCP front
  then starts with a line saying that no close match was found. Nothing is removed. In the run above it marked 25 of the
  50 questions our notes cannot answer, and 3 of the 300 they can. The right value depends on the embedding model:
  0.34 is for EmbeddingGemma on our notes, which is why `-tuned` leaves it out.
- `memoryd -verified-only rules` keeps back the rules and guardrails your record does not mark as verified and serves
  every other note as usual; `-verified-only all` serves verified notes only. Both say how much was kept back.
  `brainexport -verified-key NAME` reads the mark from your notes. Coa does not check that a verified note is true.
- `memorymcp -tell-nothing` tells the calling model to say "I have nothing on that". A small local model we tried then
  also said it for most questions whose right note was in front of it, so try it on your model first.
- A rules request may name a `task`: the answer is then the guardrails in force that the caller may see, the rules you
  always want, and the rules closest to the task that fit the budget, with the ids of what was left out.

A third profile for the lowest usage (1,200-byte pieces, share 0.1, budget 1,000, cut 0.85) was measured on an
earlier build only: 90 of 100 first, 100 of 100 found, 476 tokens per found note, on
questions about product manuals.
A rules question asked through recall fills its budget, so keep `memorymcp -default-budget` at 1,000 for those. Measure
on your own notes before you rely on these numbers.

## Limits you should know

- A recall with intent `rules` that names no rule is answered by keyword search only. Ask with the rule's own words;
  plain rewording of a rule is untested. This is not the rules call: `POST /v1/rules` returns the whole set, or with a
  `task` a part that is chosen by keyword and, when vectors are there, by meaning.
- An item that does not fit the token budget is left out. If the best note is larger than the budget, the
  answer is empty and carries `needs_budget_tokens`, the size to ask again with; the MCP front says so in words.
- Without the early stop (`cut`), an answer can carry a weakly related note below the right one, as long as it
  fits the budget.
- A question that is only a note's id finds that note, but without `-exact-id` (part of `-tuned`) it comes first only
  about half the time in our check (10 of 20). With it, 20 of 20.
- Coa does not say "nothing found" when something merely similar exists (see the numbers above). Started with
  `-weak-below`, it marks some of them (half in our check); it is off by default.
- Search over a git repository needs a local embedding server for meaning search; without one it is keyword
  search only.
- A new note arrives as a new version of the record (for git, a commit). There is no call that inserts one
  note into the live index.
- The reader takes text files up to 256 KB and leaves out binaries, links and submodules.
- A single-file store carries a hash of its content and is refused on load when the content does not match.
  The hash guards against damage, not against tampering: a store whose hash entry has been removed loads
  unchecked, as a store from an older build does.
- Builds for macOS and Linux, arm64 and amd64. Tested on macOS arm64 and Linux amd64. Windows is not supported.
- Version 0.x: the contract can still change between minor versions.

## Licence

Coa is source available under the Apache License 2.0 with the Commons Clause 1.0. The licensor is Conuco. The full
text is in `LICENSE`.

In short, and the `LICENSE` file decides where this summary and the text differ: you may read, use, change and share
Coa for free, inside a business too. You may not sell it. The Commons Clause defines selling as offering others, for a
fee, a product or service whose value comes entirely or substantially from Coa, and that includes paid hosting and
paid support of Coa itself.

Because of that condition Coa is not "open source" as the Open Source Definition uses the term; please call it
source available.

Code contributions from outside are not taken for now. Reports and ideas are welcome.

The Coa name and logo are Conuco's. As section 6 of the Apache License says, the licence does not grant
permission to use them, except as needed to describe where the software comes from.

## Third-party software

See `THIRD-PARTY.md`.
