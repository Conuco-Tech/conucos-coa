# Coa: interface and router contract 0.1

What the service promises its callers, version 0.1. A 0.x contract can still change between minor versions.

## Calls (HTTP JSON and MCP tools carry the same four)

| Call | In | Out |
|---|---|---|
| recall | caller, audience, intent, text, budget_tokens | route, items[], tokens_out, generation, fell_back |
| load_rules | caller, audience, model_build | pack_id, text, tokens_out, generation, load_id (logged) |
| remember | caller, kind, text, source | staged_id (goes to the record's own intake; the layer never writes the record) |
| explain | answer_id | route, items with path and citation, decay tier of each item |

Every item returned carries: id, kind, text, source (citation), tier, rank, and for a walk the path of typed links that reached it.

## Fixed enums (no free text)

- audience: internal | partner | public
- intent: rules | fact | multi_hop | history
- route: RULES | SEARCH | WALK
- kind: rule | guardrail | lesson | knowledge | session | chunk (same list as core/decay)

## Router table (total: every input has exactly one route)

Inputs: intent (4 values), links_ready (bool: link sidecar is of the current generation or within the allowed lag), path_found (bool, only known after a walk is tried).

| intent | links_ready | first route | if no result |
|---|---|---|---|
| rules | any | RULES | SEARCH over kind in {rule, guardrail}, with fell_back = true |
| fact | any | SEARCH | none (answer "not found", never guess) |
| multi_hop | true | WALK | SEARCH, with fell_back = true |
| multi_hop | false | SEARCH, with fell_back = true | none |
| history | any | SEARCH with masked items included | none |

Properties for the Lean model:
1. Total and deterministic: one first route per (intent, links_ready).
2. Every fallback chain ends at SEARCH or "not found" in at most one step.
3. WALK is never chosen when links_ready is false.
4. Masked items (superseded, retired) are returned only when intent = history.
5. fell_back is true exactly when the route used differs from the first choice for that intent with links_ready = true.

## Audience gate (applied after routing, before anything is returned)

| item source class | internal | partner | public |
|---|---|---|---|
| open (commercial-OK licence) | yes | yes | yes |
| internal-only source, our own words, cited | yes | yes | no |
| unknown | yes | no | no |

Property 6: no item whose source class is not "open" is ever returned to audience public. Property 7: the gate itself is monotone: any source class allowed for public is allowed for partner, and any allowed for partner is allowed for internal. (Corrected 2026-12-22 after the first Go build: this holds for the gate and for an uncut search, but not for final results in general, because the token budget and the walk's cap of three start items are applied after the gate, so a wider audience can push a different item into the cut. Property 6 has no such exception: it holds for every route and every budget.)

## Token meter (one line per call)

ts, caller, call, route, fell_back, items, tokens_out, generation, ms, and later kept (bool, set when the answer that used it was kept).
Headline measure: tokens_out per kept answer, against the same questions answered with today's lookup.

## Budget rule

recall returns items in rank order (core/decay Rank) and stops before budget_tokens is exceeded. Rules packs are never cut: if a pack does not fit, load_rules returns an error naming the size, not a partial pack.

## The explain option on recall

A recall request may carry `"explain": true`. The answer then has a `why` object on every item
(`keyword`, `meaning`, `relevance`, `freshness`) and an `explain` object (`keyword_share`, `stemmed`,
`candidates`, `masked`, `same_note`, `over_budget`, `budget_tokens`). The option never changes which items
come back, their order, rank or token count. Every count is taken after the audience gate. When no question
vector took part, `keyword_share` is reported as 1 whatever the service setting. The `why` and `explain`
objects are not counted in `tokens_out`.

Changed 2026-12-22 (later patch): each score list of a fused search is scaled by its best score among the
items the caller's audience may see, and hidden items take no part. For an audience that sees everything the
results are unchanged.

Changed again 2026-12-22 (audience views): each audience searches its own view. The keyword index, its word
statistics and the meaning scan are built from, and run over, only the items that audience may see. Property,
tested: an audience's answer is byte for byte the answer of a store that never held the items it may not see,
for every route, with explain on, with and without stemming, at keyword shares 0, 0.3 and 1. Audiences that see
the same items share one index, so the cost is one extra keyword index per distinct visible set (at most three).
The outside index process serves only a view that holds every item; a narrower view is scanned in process over
its own rows.

Cost that remains: a view narrower than the whole store scans its vectors in process on every request
(rows x vector size), without the outside index. Measured for the same Go scan earlier: about 8 ms at 5,700 rows
and about 500 ms at 335,000 rows. A large partner or public store will need its own index process per view.

Limit that remains: timing. A narrower audience's request does not touch hidden items, but the service's load
and memory use still depend on the whole store.

## Remember (POST /v1/remember)

Offered only when the service runs on the owner-only socket with an inbox folder set. Body fields: caller, kind
("knowledge" or "lesson"), title, text, and one or both of source_id (the source's id in the catalog) and
source_url (http or https). Optional: family (any short label for the maker or family of the model that wrote the note: lower case letters, digits, dashes, dots and underscores, at most 32 bytes, starting with a letter or digit; empty means unknown),
class ("open", "internal" or "unknown"; empty means "unknown"), area (lower case letters, digits, dashes),
points (up to 10 short lines), quote (one exact quote from the source, at most 25 words). Rules and guardrails are
not taken this way. Answer: id, created, status "pending".

File format (schema "memory-inbox/1"): schema, id, received_at (UTC, RFC 3339), text_sha256, then the fields
above. A sample is in contract/inbox-sample/. A reader takes only names ending in .json and may move handled files into a
subfolder (for example done/ or refused/); files appear under their final name only when complete.

- A remembered note is not part of the record. It is one file in the inbox folder, waiting for the record's
  owner to review, merge or drop it. Nothing in the inbox is searched or returned by recall or rules.
- The id is a hash of kind, class, title, text, points, quote and source (class is in it so that the same note
  handed in under a stricter class is kept as its own file), so the same note handed in twice is stored once and the
  first copy stays.
- Limits: title 200 bytes, text 8,000, source id and address 500 each, quote 400, 2,000 notes waiting (exact: one hand-in at a time). No control characters.
- Text fields take only visible characters and the plain space (plus line breaks in text): no control, format,
  zero-width or direction-changing characters, no other kinds of space, nothing unassigned or private-use, no
  blank-drawing letters, no variation selectors, at most three combining marks in a row. Look-alike letters from
  other scripts are still possible, so a reviewer should not trust appearance alone.
- source_url must parse as http or https with a host, no user name or password, and a port (if given) from 1 to
  65535, written as a plain number: an empty port after the colon or a leading zero is refused. The host is at most 253 bytes, each label 1 to 63. A host written as an IP address is accepted only when
  the address is public: loopback, private, link-local, unspecified, multicast, shared carrier space 100.64/10
  (which a tailnet uses), test and documentation ranges, reserved space 240/4, NAT64 and 6to4 forms, and zoned
  addresses are refused. A public IP address is accepted. A host written as a name needs a dot and a last label
  that starts with a letter, which refuses the number-only, hex, octal and short spellings of an address. Refused
  name endings: .localhost, .local, .localdomain, .internal, .lan, .home, .corp, .home.arpa, the reverse-lookup
  zones, and the known services that turn an address inside a name into that address (nip.io, sslip.io, xip.io,
  localtest.me, lvh.me, vcap.me, lacolhost.com), and each of those names on its own. That list cannot be complete, and names are not looked up, so a
  name that resolves to a private address still passes. Nothing in this service fetches the address; a reader of
  the inbox must not fetch it without its own check.
- A body with anything after its one JSON object is refused, on every call. JSON keys match without regard to
  case and a repeated key takes its last value (the Go decoder's behaviour).
- An accepted note is on disk, and its folder entry synced, before the answer says so. A crash mid-write can leave
  a file named .tmp-*; readers skip those.
- Not checked here: that the source says what the note says (the Brain's own checks do that), a note's class
  against the socket's audience ceiling, and the rate of hand-ins beyond the 2,000 cap.
- The inbox folder must be owned by the service user with mode 0700, checked on every call.
- The caller name is what the caller says it is. The socket proves only that the caller runs as the service
  user. Named, per-caller sign-in is a later step.
- The socket folder check (owner, mode 0700) runs once at start and does not look at the folders above it.
  Deploy on a path only the service user can change all the way down.

## MCP front (memorymcp)

A tool that speaks the Model Context Protocol starts memorymcp as a child process (stdio transport, one JSON-RPC
message per line) and gets three tools: recall, load_rules and, when the front is started with -remember, remember.
The front passes each call to the memory service on its owner-only socket and holds no data.

- Protocol: revision 2026-07-28 (no handshake; server/discover; version named per request; version errors use
  code -32022) and the handshake revisions 2025-11-25, 2025-06-18, 2025-03-26 and 2024-11-05.
  A request that names 2026-07-28 must also carry the client's capabilities as an object (else -32602), and
  ping and initialize are not methods there (-32601). The -32022 error lists only 2026-07-28, because the
  handshake revisions are reached through initialize, not by naming them on a request. server/discover and
  tools calls with no version named are still served, which is lenient and harmless on stdio.
- The audience and the caller name are fixed by flags when the front starts. A model cannot set either: extra
  arguments are refused. The service still enforces its own ceiling per socket.
- In recall's text every line of stored text starts with the mark "> ", and header values (title, id, kind,
  source, path) are printed on one line with any line break or other control character turned into a space.
  The fields of the header line under the title (id, kind, source, freshness, reached by) are parted by " | ";
  inside a value, and in the title line too, a backslash is doubled and "|" is written "\|", so a "|" with an even number of backslashes
  in front is always the service's own and a stored value cannot add a field. Only lines without the mark
  come from the service, so stored text cannot pass itself off as another note's header. The first line says so.
- An answer from the service that cannot be read (or was cut at the 8 MB cap) is returned with isError true by
  all three tools. Nothing found is an answer, not an error.
- load_rules with no budget returns the whole pack; -max-budget caps only a budget the model names. Rules are
  not cut short by default on purpose.
- recall answers as compact text (title, id, kind, source, text per note), not JSON, to save tokens. A model can
  ask for at most -max-budget tokens (default 8,000); the default per call is 1,000.
- Limits: messages over 1 MB are refused; calls are handled one at a time; cancellation notices are ignored; a
  call to the service times out after 30 seconds.
- Not yet: the front sends no question vector, so recall through MCP is keyword search only until the service
  embeds questions itself. Recalled text is labelled as reference material, but a note that holds instructions
  can still mislead a model that reads it; what enters the record is the control.

## Live update

The service takes a new generation of the record while it runs.

- Start memoryd with `-current FILE` in place of `-items`. FILE is a small JSON pointer:
  `{"generation":"...","items":"name.jsonl","vectors":"name.f32","dim":768,"links_ready":false}`. Only generation
  and items are required. File names are relative to the pointer's own folder and must stay inside it; an
  absolute name or one that leaves the folder is refused. Unknown fields are refused. At most 16 KB.
- To publish: write the data files completely, then write a new pointer beside the old one and rename it over
  it. The service looks at the pointer every `-reload-every` (default 2 s; 0 turns the watch off) and also
  reloads on a hangup signal, from any source (`-items`, `-store`, `-pg-schema`, `-current`). A `-store` file is
  watched the same way.
- A new generation is loaded beside the one in use and swapped in one step. Calls already running finish on
  the generation they started with, and every answer names its generation. If the load fails for any reason
  (bad pointer, missing file, bad line, vector count that does not match) the generation in use stays, the
  cause is logged, and the next change of the pointer is tried afresh. A pointer that is gone is not a change.
- `GET /v1/status` returns generation, items, loaded_at, loads, failed_loads and last_load_failed. Counts and
  times only; the cause of a failed load is in the service log. A listener started with `-allow-remote` does
  not serve it.
- During a swap both generations are in memory. With `-index-socket`, the index process keeps its old vectors
  until it is restarted; its answers then fail the service's own check and the in-process scan answers.
- Not in this step: adding one note by a call. A new note still arrives as a new generation. With the git
  reader below that is a commit.

## Git reader

`gitexport -repo PATH -out-dir DIR [-rev main] [-publish] [-every 5s]` reads a local repository at a commit and
writes `DIR/git-<commit>.jsonl`. The commit id is the generation. With `-publish` it replaces `DIR/current.json`,
so a memoryd started with `-current DIR/current.json` serves each new commit without a restart; with `-every` it
keeps watching the revision.

- Read-only and local. It never checks out, fetches, pushes or writes to the repository, and it reads the
  commit, never uncommitted files.
- The repository's own settings never reach git. A repository's configuration file can name programs for git to
  run, so git is never pointed at the repository. It works in an empty repository of the reader's own, in a
  temporary folder that is removed afterwards, and is given only the repository's stored objects. It runs with
  no system or user configuration, no prompts, no pager and every transport refused, and only the commands
  rev-parse, cat-file and ls-tree.
- `-rev` is `HEAD`, a branch, a tag, a full reference name or a full commit id. The reader resolves names itself
  from the repository's plain files (HEAD, refs, packed-refs). Short ids and expressions such as `main~2` are
  refused, as are repositories that use the reftable format for names.
- Refused outright: a `.git` that is a file or a link (a linked work tree or a submodule folder; give the main
  repository), and a repository that borrows objects from another folder (objects/info/alternates).
- What is taken: regular files with a selected ending (`-ext`, default Markdown, text and common source
  files), under the selected folders (`-path`, default all), up to `-max-file-bytes` (256 KB), valid UTF-8 text
  without NUL bytes. Links, submodules, binaries and empty files are left out and counted.
- Each file becomes an item with id `git:<path>` (stable across commits), kind knowledge, the class given by
  `-class` (default unknown, the strictest), source `<name>@<commit 12>:<path>`, created and verified day =
  the commit's day. Files longer than `-chunk-bytes` (2,000) are split; later pieces are `git:<path>#<n>`.
- Front matter declares nothing by default: a file cannot make itself a rule, change its class or claim another
  id. Only with `-notes`, for a shelf of our own notes, does a Markdown note keep its declared id, kind, status,
  class, dates and links.
- With `-embed-url` (and `-embed-model`) every export gets a vector file, `git-<commit>.f32`, and the pointer
  names it, so a new commit is found by meaning as well as by keyword. Only new or changed text is sent to the
  embedding server; unchanged text reuses its vector from `embed-cache.bin`, keyed by model and prepared text.
  If any vector cannot be made the commit is not published and the generation in use stays. Without
  `-embed-url` the export has no vectors and is found by keyword search only.

## Embedding on this machine

- The embedding server address must be http on a loopback IP address written as numbers (127.0.0.1 or [::1])
  with a port: no host names, no other machine, no redirect followed, no key sent. Question and note text goes
  nowhere else through this path.
- memoryd with `-embed-url`: a recall that brings no vector has its question embedded here (prefix
  `-embed-query-prefix`, wait at most `-embed-timeout`, default 400 ms), so callers such as the MCP front get
  fused search without embedding anything themselves. If the server is slow, down, or returns another vector
  size, the call is answered by keyword search and the answer says `"meaning": false`. A caller's own vector
  is always used as given. The meter line carries `embedded_here`.
- The prefixes must be the ones the stored vectors were made with (defaults: "task: search result | query: "
  for questions, "title: {title} | text: " for notes, note text cut at 2,000 characters). Vectors are scaled to
  length 1; an answer with a wrong count, size or a value that is not a number is refused whole.

# Further rules, by subject

## Export from notes (brainexport)

- `brainexport` stops with the id when a note's id equals the id of a piece of another note.
- `brainexport` writes its output to a temporary file beside the target and renames it.
- `brainexport` leaves out the "## Sources" and "## Provenance" sections of a note, each from its heading to the next "## " or "# " heading, and keeps every other section, also one that follows them. The heading must be exactly that word (spaces and one colon may follow): a section such as "## Sources of error" stays. Before, everything after the first such heading was dropped.
- `brainexport` never cuts a note without saying so. A note longer than the size limit is exported as its first part, ended at a paragraph break where there is one in the second half of the limit (else at a line break, else at a space), and the item's `parent` is set to its own id. A rule or guardrail is never cut; one over the size limit is exported whole and named on the error output.
- `brainexport` with `-chunk-bytes` sets `parent` on every piece of a split note, the first piece too. An item with `parent` is only a part of the note that `parent` names; an item without it holds the whole text of its note. The git reader marks the pieces of a split file the same way.
- `brainexport` follows a note's `supersedes` field: a note that is active by its own status line, but is named in the `supersedes` field (or a `supersedes` link) of a note that is active or superseded, is exported as superseded, and the ids of the notes marked this way are printed so the record can be put right. A retired note, or one with a status the program does not know, supersedes nothing. Notes that supersede each other in a circle keep the status they were written with and supersede nothing; their ids are printed.

## Git reader and gitexport

- With `-notes`, `-class` is the most open class a note may declare for itself. A note that declares a more open class gets `-class`. The default, unknown, therefore keeps every note to the internal audience until the operator opens the read.
- With `-notes`, `gitexport` publishes `links_ready: true`, so graph recall works on a git shelf. Without `-notes` there are no links and it stays false.
- A pointer may carry `items_sha256`, `vectors_sha256` (SHA-256, 64 lower-case hex digits) and `embedder` (the model name the vectors were made with). Each is optional. `gitexport` writes all that apply.
- `gitexport` never prunes the export that `current.json` names, also on a run without `-publish`.
- The git reader refuses a repository whose `objects` folder holds anything but folders and regular files (a link, a pipe, a device), and a `packed-refs` that is not a regular file is refused before it is opened. `gitexport -read-timeout` (default 10 minutes) bounds one read. These are looks before the read, not locks: a repository that someone else changes during the read is outside the guard.
- The git reader also refuses a file under `objects/` that has a second name (a hard link). A clone made with `git clone --local` shares its packs that way; clone with `--no-hardlinks`.
- A JSON Lines record is refused past 5,000,000 items or 4 GB. A git read is refused when the selected files are over 2 GB together.
- `gitexport -allow-hardlinks` (library: `Options.HardLinks`) accepts object files that have a second name, as a plain local `git clone` makes them. Off by default. For a repository of your own only.
- The git reader reads a commit's file listing entry by entry instead of holding it whole. An entry longer than 8 KB (a path of several thousand bytes) is passed over and counted under "path is too long".
- A git file listing that ends inside an entry is refused whole, also when git reported success.
- An entry of the listing is read up to 8 KB including its mode, type, id and size, so the longest path kept is a little over 8,100 bytes.
- When git has ended and another process still holds the file listing's output open, the read is refused 5 seconds later; it does not wait for that process.
- A commit with no files and a commit where nothing was selected both end as "nothing selected".
- `gitexport` and `brainexport` list their folders by name and never read a folder name as a pattern. `brainexport` passes over a shelf folder that does not exist and says so on its error output, so one shelf list fits stores that lack a shelf; it stops when a folder exists but cannot be read, and when none of the named folders exists.
- The git reader no longer marks an item as verified on its commit day; the commit day stays its created day.

## Single-file store

- A single-file store in which an id appears twice is refused on load, as the JSON Lines record and the database already were. Writing a store refuses a snapshot over the size a store may have (5,000,000 items, vector size 8,192, 1 GB of vectors).
- A single-file store records a SHA-256 over its rows (`content_sha256` in its meta table). On load the hash is computed again from the rows read, and a store whose content does not match is refused. A store written before this has no hash and loads as before.
- Writing the same snapshot twice gives the same single-file store, byte for byte.
- Writing a single-file store first removes temporary files of its own kind in the target folder that have not changed for an hour; a writer that was killed leaves such files. Only plain files named `.store-<digits>.tmp`, with or without `-journal` behind, are taken, and only in that folder.

## Stopping, signals and the meter

- On a terminate or interrupt signal memoryd stops taking calls, gives calls in flight 10 seconds to finish, then closes its index connection and its meter file and ends. A socket listener removes its socket.
- The hangup signal, besides asking for a reload, reopens the meter file at its path. To rotate the meter: rename the file, then send the signal. If the path cannot be opened, the file already open stays in use.
- A second terminate or interrupt signal ends the wait for calls in flight at once. A stop that cut calls still ends with exit code 0; the log says that calls were cut.
- The hangup signal always does both: the reload and the reopening of the meter file.
- The meter path is opened as given and follows links; it is the operator's own path, like the pointer's folder.
- A call that a stop cut off gets no answer and no meter line, so its usage is not metered.

## Service limits

- `memoryd -max-inflight N` (default 64): a call that arrives while N are being worked on is answered `503` with `Retry-After: 1` at once.
- The scoring arrays of one recall take up to 12 bytes for every item of the store while it is worked on: about 77 MB for 64 calls at once on 100,000 items. That is not the whole memory of a call; hit lists, sorting and the answer come on top. On a very large store set `-max-inflight` lower.
- `GET /v1/status` is answered also when all `-max-inflight` places are taken.
- An answer holds at most 200 items, whatever the budget. Items left out for that reason are counted under `over_budget`.
- `memoryd` reads a request's body before it takes one of the `-max-inflight` places and writes the answer after giving the place back. A caller that sends or reads slowly holds only its own connection, for as long as the server's timeouts allow. Request bodies are at most 256 KB.
- Finished answers waiting for callers that have not read them yet are bounded at 64 MB together. An answer that would go over the bound is dropped and its caller gets 503 with `Retry-After`, like a call over `-max-inflight`. For `POST /v1/remember` the note is already stored at that point; sending it again is safe (same note, same id).
- A caller name is at most 100 bytes on recall and on the rules pack; a longer one is refused.
- memoryd holds at most 512 connections open; further ones wait in the system's queue.

## MCP front

- The MCP front tells the model when the service's answer was too large to pass on (over 8 MB), instead of saying the service did not answer.
- `memorymcp -cut` sends that value with every recall.
- The MCP front sends a recall without an intent as a `fact` request, so a front started with `-cut` shortens those answers; requests that name `rules`, `history` or `multi_hop` are never shortened.
- `memorymcp -fact-budget` sets the budget of a `fact` recall that names none (a recall without an intent counts as `fact`); `rules`, `history` and `multi_hop` keep `-default-budget`. 0, the default, means no separate fact budget. A budget the model names always wins.

## Index process

- The index process (`memory-index`) refuses to serve unless the socket's folder belongs to its own user and is closed to group and others (mode 0700), the same rule as the Go listener, and unless the lock file's name is a plain file and the one it opened. At most 2 scans run at once; a further request waits.
- The index process never creates its lock file through a link, and closes a connection that has been idle for 15 seconds.
- The index process and the embedder are trusted helpers of the same user. Scores of returned rows are checked; that the index returned every near row is not.
- One search of the index process has one deadline; a second try on a fresh connection uses what is left of it.
- The index process refuses a vector file that is not a regular file or is larger than 8 GiB, before reading it.
- Meaning search uses the index process only while the items that are not active are at most one eighth of the store (and at most 10,000 rows are asked of it); above that the service scans its own vectors. The answer is the same either way.

## Rules

- A rules pack with `budget_tokens` 0 or absent has the limit 200,000 tokens (the MCP front: its own largest budget). A larger pack fails as before and says its size; a pack is never cut.
- In a rules pack, every kind of line break in a rule's text is one line break, and a text line that starts with `Source:` is quoted with `> `. The one unquoted `Source:` line under a header is the item's own source.
- The rules pack is built once per generation and audience and reused; its bytes and id do not change between calls.
- In a rules pack, a body line of `###` followed by a space or a tab, or `###` alone, is written with one more `#`.
- A recall with the `rules` intent is answered by the exact rule lookup or, when no rule is named, by keyword search alone: the service does not embed a rules request, so meaning search and the keyword share play no part in it. A caller that sends its own `vector` with a rules request gets fused search as for other intents. Ask for a rule with the rule's own words.

## Pointers, stores and live update

- A pointer may only name plain files: a name that is a link, a folder, a pipe or missing is refused, and the generation in use stays. (A folder on the way to the file is not checked; the pointer's folder belongs to the operator.)
- A pointer or store state whose load failed is tried again by the watch, after 1, 2, 4 ... up to 32 intervals, until it loads or the file changes.
- `memoryd -require-hashes`: with `-current`, a pointer that carries no hash for a file it names is refused.
- A live update closes the index-process connections of the generation it replaced.
- A pointer's files must lie in the pointer's folder with no linked folder on the way.
- memoryd refuses stored vectors made with another embedder than `-embed-model`, for a store and a database as for a pointer. A database load has a deadline of 5 minutes.

## Recall and search

- `meaning` in a recall answer is true only when meaning search took part: vectors on both sides, a keyword share below 1, and a route other than the exact rule lookup.
- A graph walk never returns more than 50 reached items, also when one item has more links than that.
- Stemming leaves words longer than 64 bytes as they are.
- When a hash is given, the service hashes the bytes it loads, and a file that does not match is refused: the generation in use stays. The check is on the loaded bytes themselves, not a second read.
- When `embedder` is given and the service embeds questions (`-embed-url`), its `-embed-model` must be the same name, or the generation is refused. A model swapped under the same name is not detected.
- Meaning search outside the history route takes its nearest rows from active items only. Superseded and retired items were already never returned there; now they also cannot fill the nearest-row list and push active items out. (With such items in a store the index process is still used: it is asked for as many more rows as there are items that are not active, up to 10,000 rows in all, and those are dropped. Past that the scan runs in the service itself.)
- A recall request may carry `cut`, a number from 0 to 1 (0 or absent: off). For the `fact` intent, after the first item, the first item ranked below `cut` times the first item's rank ends the answer. The answer is always the front of the answer the same request gets without `cut`; the first item is never dropped. The `rules`, `history` and `multi_hop` intents ignore it, whichever route answers them, so a rules request is never shortened. With `explain`, `below_cut` counts the items left out this way.
- A recall item that is not current carries `status`, "superseded" or "retired"; an active item carries none. Such items are returned for the `history` intent only, as before. The MCP front then writes "status: superseded, no longer current" on the item's header line in place of a freshness word, and "part of a longer note: <id>" for an item with `parent`.
- The rank of an active item is its relevance alone: age does not move it. Started with `-age-ranking`, the service lowers the rank of older items. Superseded and retired items are masked either way.

## Walks from both ends, the meaning floor, and answers that need a larger budget

- The three settings below are off by default and change no answer until they are set.
- `memoryd -walk-inbound`: a walk also follows a link from the item it names back to the item that names it. The record states a link once, on one of its two items; with this setting the walk reads that same stated link from either end. It never follows a link the record does not hold, and the rules of a walk are unchanged: it starts from, passes through and returns only active items the audience may see, relevance halves per link, at most 2 links from a start item and at most 50 reached items. Off (the default), links are followed one way.
- A walk item's path names each hop. `rel>id` is a link that the item before names; `rel<id` is a link that names the item before, and appears only with `-walk-inbound`.
- `memoryd -walk-linked-first`: a walk answer is ordered by closeness instead of by rank: each start item is followed at once by the items one link away from it, start items in search order, and items further away come last. Every item keeps the rank it would have in rank order; only the order differs, and with it which items a budget has room for. The first item is the same either way. Off (the default), the answer is in rank order, so the other start items come before any linked item. A search answer is never reordered by this setting.
- `memoryd -min-meaning F` (F from 0 to 1; 0, the default, is off) sets a meaning floor. A `fact` or `multi_hop` request whose best meaning-search score, among the items the audience may see, is below F gets an empty answer with `not_found` true and `below_floor` true, whatever its keywords matched: the record holds nothing close enough, and the service says so in place of returning the nearest of the far items. The floor acts only when meaning search took part (the question has a vector, the store has vectors, and the keyword share is below 1); a request answered by keyword search alone is never emptied by it. `rules` and `history` requests are never emptied by it. The score is the plain product of the question vector and the item vector, the cosine for vectors of length one; the right value of F depends on the embedder and has to be measured on questions with and without an answer.
- With `explain`, the answer's explain block carries `best_meaning`, that best score, when meaning search took part. It is taken from the audience's own list.
- A recall answer that is empty only because the best item is larger than `budget_tokens` carries `needs_budget_tokens`, the size of that item, and `not_found` stays true. The field is absent when anything is returned and when nothing matched. It is taken after the audience gate, so it never tells the size of an item the audience may not see. The MCP front then answers that a note matches and names the budget to ask for, in place of "Nothing in memory matches".

## Linked walks, the weak-match mark and proposals

All settings in this section are off by default.

- `memoryd -walk-lead N`, with `-walk-linked-first`: the first N start items of a walk come before any linked item, then the items linked to each start item in turn. 0 and 1 mean one. Ranks are reported unchanged; only the order differs, and so what a small budget holds.
- `memoryd -walk-by-question`, with `-walk-linked-first`: the items one link away from a start item are put in the order of their own search score for the question, best first; linked items the search did not score follow in the order of the links.
- `memoryd -walk-fill`, with `-walk-linked-first`: once the first item of a walk answer is in, an item that does not fit the rest of the budget is passed over and later items that fit are taken. The budget is never exceeded. The first item is never passed over. A search answer is not filled this way: it still ends at the first item that does not fit.
- `memoryd -weak-below F` (0 to 1): a `fact` or `multi_hop` answer whose best meaning-search score is below F is returned exactly as without the setting and carries `weak_match: true`. Nothing is removed, reordered or reworded. It is never set on an empty answer, on `rules` or `history` requests, or when meaning search took no part. The MCP front then begins its text with one line saying that no close match was found and that the notes are only the nearest stored text.
- `needs_budget_tokens` is only present on an empty answer. After a walk that fell back to search it names the first item of the search answer.
- The remember call takes any short label as `family`; the service names no model maker and requires none.
- The MCP front answers `load_rules` without a `model_build` with a message that names the missing field, before the service is called.
- `gitexport -notes` says on its summary line how many notes declare a more open class than `-class` allows and were taken under the stricter class. What is published is unchanged.

## A question that is only an id; notes too large to return

- `memoryd -exact-id`: a `fact` or `multi_hop` question that is nothing but the id of an item, or of a note that was split into pieces (then its first piece), with letter case and outer spaces ignored, gets that item first. Its relevance is reported as 2, above every searched item, whose relevance is at most 1 when meaning search takes part; when keyword search answers alone it is 2 or twice the best score among the other items, whichever is larger. Neither `-min-meaning` nor `-weak-below` acts on such an answer. With `-age-ranking` the named item's rank is not lowered by age, so it stays first; an item that age ranking masks as expired is left out as it is without the setting. The item must be active and open to the request's audience: an id the audience may not see is treated as any other text, so nothing in the answer tells of it. The time an answer takes is not protected: see the limit on timing above. `rules` and `history` requests are untouched. In a `fact` recall with `cut` above 0.5 the items after the named one fall below the cut, so the answer is that item alone.
- With `-walk-fill`, a piece of a split note that is passed over because it does not fit no longer stands for its note: a later, smaller piece of the same note may be returned. Still one piece per note at most, and the budget is never exceeded.
- The MCP front, for an empty answer whose `needs_budget_tokens` is above the front's own largest budget, says that the note cannot be returned on this connection and gives both numbers.

## Rules packs for a task

A rules request that names no `task` gets the whole pack.

- `POST /v1/rules` takes three optional fields. `task` is the job in plain words. `always` is a list of up to 200 rule ids. `vector` is the meaning of the task, from the same embedder as the stored vectors; `memoryd` started with `-embed-url` embeds the task itself when none is sent.
- With a `task`, the answer is a selected pack. Only what the whole pack would hold can be in it: active rules and guardrails that the audience may see and the trust level serves. It holds all of those guardrails, those of the rules that `always` names, and then the rules closest to the task, best first, for as long as a whole rule fits `budget_tokens`. A rule that does not fit is passed over and a smaller one further down may still be taken. A rule the task does not match at all is left out.
- No rule is cut or reworded. Each rule in a selected pack is the same bytes as in the whole pack, and the pack is written in the whole pack's order (guardrails, then rules, by id), so one set of rules is one text and one `pack_id`.
- The service does not decide which rules are the hard ones: `always` is the caller's list. If the guardrails and the `always` rules alone are over the budget the call fails with status 413, as a whole pack over the budget does; nothing is dropped to make room.
- The answer carries `selection`: `always_items` (how many items are in whatever the task), `always_missing` (the `always` ids that are not an active rule or guardrail the audience may see, as the request wrote them; a hidden, superseded and unknown id look the same), `left_out` (the ids of the active rules the audience may see that are not in this pack) and `meaning` (see below). A caller always learns that the pack is a part and which rules it lacks.
- Only rules are ranked and only rules are returned. Keyword and meaning scores are each scaled by the best score among the rules that are left once the always part is taken, and joined with the service's keyword share. The keyword scores come from the index of everything that audience may see, so how rare a word counts depends on its notes too, and two rules can change order when notes are added. Meaning scores compare the task with the rules alone.
- `budget_tokens` counts the text of the pack. The lists of ids come on top: `left_out` and `unverified.left_out` hold one id for each rule or guardrail they name as kept out, and `always_missing` repeats the ids of the request that were not found.
- The size limit of a `/v1/rules` request body is 256 KB, with or without a task, so that a vector fits.
- `always` or `vector` without a `task`, a task over 8,000 bytes, more than 200 ids, or an empty id is refused with status 400.
- The meter line of a selected pack adds counts (`selected`, `always_items`, `always_missing`, `left_out`, `meaning`, `embedded_here`). The task text is not logged.
- The MCP front's `load_rules` tool takes the same optional `task` and `always` (not `vector`: the service embeds the task when it has an embedder). A call without a task sends the service a body without either field. For a selected pack the answer's first line says that it is a part of the rules chosen for the task and how many other rules in force are not included, and how many `always` ids were not found; the rule text follows unchanged.
- A refused `remember` call names the field that failed, for example `inbox: note refused: title`. It names the field only, never what the field held.
- With `explain`, `over_budget` also counts a piece that `-walk-fill` passed over; and with `-exact-id`, when two ids differ only in letter case, the question resolves to the first of them, in record order, that is active and open to the audience.
- A vector sent to a service that holds no vectors is ignored. On the 413 answer for an always part over the budget, `selection.left_out` is null: no pack was made. Every 413 answer carries `unverified` when the trust level keeps rules back.
- `selection.meaning` is true only when meaning search ranked rules for the pack, that is when a vector was there (sent, or made by the service), the service holds vectors, its keyword share is below 1 and at least one rule was left to rank after the always part. In every other case it is false.
- `memoryd` checks a rules request before it embeds the task. A request that is refused (bad audience, model build, budget, caller, task or always, or an always part over the budget) is not sent to the embedder.
- The MCP front refuses more than 200 ids in `always` itself, with a message that says so, before the service is called.

## Trust level (-verified-only)

- `memoryd -verified-only LEVEL` sets a trust level for the whole service: `off` (the default), `rules` or `all`. An item is verified when its `verified_day` is set in the export. The owner of the record decides what verified means and sets the date; the service only reads it.
- `rules`: a rule or guardrail that is not verified is in no rules pack, whole or selected, and in no answer of any intent. Naming it in `always` does not bring it back: it is listed in `always_missing`. Other items are served as usual.
- `all`: only verified items are served. An unverified item is in no keyword index, no answer, no pack and no walk, and a question that is only its id does not reach it.
- The level is enforced by the service, not asked of the reader. No request field widens it.
- Items the level keeps back take no part in scoring: word statistics are those of a store that never held them.
- A recall answer carries `unverified_withheld`: the number of active items the audience may see by class that the level keeps back. A rules answer carries `unverified.left_out`: the ids of the rules and guardrails kept back, in pack order. An audience is never told the id of an item its class hides. Both are absent when nothing is kept back.
- At start and at each live update the service logs how many items and how many rules the level keeps back, as counts only.
- `brainexport -verified-key NAME` copies the date (YYYY-MM-DD) under that front matter key into `verified_day`. Without the flag, or for a note without a date there, `verified_day` stays 0. Pieces of a split note carry the note's date. The git reader never marks an item verified.
- The MCP front says in its first lines when rules or notes were kept back, with the count and without ids. Two answers leave it out: a note that needs a larger budget, and a rules pack over its budget.
- What this does not do: it does not check that a verified note is true, and it does not judge text. It keeps to what the record says about each item.
- While a level keeps anything back from an audience, the outside index (`-index-socket`) is not asked for that
  audience: it holds vectors of items the level withholds. Search then scans the vectors in process. Answers are the same; the index's speed-up is lost.
- The start line counts what the level keeps from the internal audience, whatever audience the service serves.
- `verified_day` is also the date that `-age-ranking` counts from. With `-verified-key` in the export and
  `-age-ranking` on, marking an item verified can move its rank.
- `unverified_withheld` counts active items only: a superseded item kept back from a history answer is not counted.

## Linked notes beside a cut answer (linked_cut)

- A recall may send `linked_cut`, 0 to 1 (0, the default, is off; other values are refused with 400). It acts only on an
  answer that `cut` ended, so only on the fact intent answered by search, and only when the links are ready.
- Such an answer may take up to two more items: items the record links to an item already in the answer, whose rank is at
  least `linked_cut` times the first item's rank. They follow the other items, best first, within the token budget and
  the item limit, one piece per note. Links that point at an item count too when the service runs with `-walk-inbound`.
- The answer without `linked_cut` is the exact front of the answer with it. An added item carries `path`: the id of the
  item it hangs on, then `REL>ID` for a link from that item to it, or `REL<ID` for a link from it to that item.
- The audience rule is the same as for every other item: a link to an item the audience may not see adds nothing and is
  not mentioned.
- When search by meaning took part in the answer, `linked_cut` does nothing unless the service runs with
  `-linked-cut-by-meaning` (off by default). The service does not say in the answer that it was ignored.
- `memorymcp -linked-cut N` sends it with every fact question, together with `-cut`. A service that does not
  know the field refuses it with 400, so update and restart the service first, then the front.
- What was measured, on used questions (2026-12-25), 3,218 notes, `cut` 0.95, budget 2,000. The value was picked by a rule
  set before the run: the most pairs found among 0.8, 0.7, 0.6, 0.5 and 0.4, with at most 10% more tokens on the 300
  ordinary questions.

  | search | `linked_cut` | both notes, of 60 two-note questions | their mean tokens | a right note, of 300 ordinary questions | their mean tokens |
  |---|---|---|---|---|---|
  | by meaning | off | 9 | 808 | 299 | 524 |
  | by meaning | 0.8 | 25 | 980 | 299 | 554 |
  | by meaning | 0.6 | 33 | 1,171 | 299 | 625 |
  | keyword only | off | 2 | 794 | 247 | 606 |
  | keyword only | 0.8 | 8 | 923 | 248 | 625 |
  | keyword only | 0.6 | 19 | 1,025 | 248 | 654 |

  On 100 further one-note questions 0.8 cost more: mean tokens 524 and 617 by meaning, a right note for 99 both times.
  This is a tuning result, not an independent held-out evaluation.

## Rare words

A keyword search whose words are rare does not walk every document. When its words are found fewer times than one for
every 128 documents, only the documents found are touched. Scores, order and fields are the same either way.

## The tuned set (-tuned)

- `memoryd -tuned` sets `-keyword-share 0.1 -walk-inbound -walk-linked-first -walk-lead 2 -walk-by-question -exact-id
  -linked-cut-by-meaning`. `memorymcp -tuned` sets `-cut 0.95 -linked-cut 0.8 -fact-budget 2000 -linked-budget 2000`.
  A setting named on the command line wins, also when it is named with its default. The program logs which it set and which it kept. `memorymcp` refuses to start
  when either of these two budgets is above its `-max-budget`, so with `-tuned` a `-max-budget` below 2,000
  needs both budgets named too.
- `-weak-below` is not in the set: its value belongs to one embedding model and has to be measured for each.
- `memorymcp -linked-budget` is the budget of a `multi_hop` recall that names none; 0, the default, keeps
  `-default-budget`.
- `memorymcp -tell-nothing` (off by default) adds to the front's text that the caller should say "I have nothing on that"
  when the notes do not answer. A small local model that was tried with such wording also said it for most questions whose
  right note was in front of it. `weak_match` and `not_found` are signals a caller can use in code instead. Neither says
  whether the returned notes answer the question.
- After each load, also one that is refused, `memoryd` collects garbage and asks the runtime to return unused memory to
  the system. Memory still in use stays.
