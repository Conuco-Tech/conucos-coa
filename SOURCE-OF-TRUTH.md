# The rule Coa is built on: the record is the source, Coa only digs

Coa is named after the digging stick used on a conuco. The name is the design: your knowledge store is the
field, and Coa is the tool you dig with. This page calls that store "the record". At Conuco the record is a
set of reviewed notes we call the Brain; for you it is whatever store of notes, lessons and rules you keep.

The rule, in Conuco's words:

1. The record holds the truth. Coa finds and serves what is there. If something has not been updated in the
   record, then what the record says is the most up to date information there is.
2. Coa does not recreate information. It never writes to the record and never writes text of its own into a
   note's text. There is no language model in Coa: it generates no text. For search by meaning it uses
   vectors from an embedding server that you run on the same machine.
3. Coa does not present information in a way that can be misread. Text is served as stored. Where Coa returns
   less than a whole note, it says so in a way a reader cannot miss.
4. What is current is decided by the record: its status and supersede marks. Coa follows them and adds no
   judgement of its own about which note is true.
5. The record is a separate thing from Coa. Keeping it correct and up to date is its owner's job.

Coa is therefore only as good as the record under it. A well kept record, with clear titles, sources, status
lines and supersede marks, is what makes the answers good.

## How this version stands against the rule

Holds:

- Nothing in Coa generates text and no call writes the record. The same question on the same record, with the
  same embedding server, gives the same bytes.
- The JSON answer carries each item's text exactly as it is in the loaded record. The MCP front puts "> " in
  front of every stored line and says so in its first line; apart from that it only turns other kinds of line
  break into a plain new line.
- A note marked superseded or retired is never returned as current. It is returned only to a request with
  intent `history`, and is then labelled with its status.
- `brainexport` follows a note's `supersedes` field as well as the old note's own status line, and prints
  which notes it marked. Notes that supersede each other in a circle are a record that contradicts itself:
  Coa leaves their status as written, names them on the export's error output, and the owner decides.
- `brainexport` leaves out only the sections headed exactly "## Sources" or "## Provenance" (the citation is
  kept as the item's source). Every other section is kept.
- A note is never cut without a mark. A note over the size limit is exported as its first part, ended at a
  paragraph, and marked as a part. Every piece of a split note is marked as a part. A rule is never cut.
- A rules pack asked for without a task is never cut and never ranked: every active rule the audience may see, or an
  error. A pack asked for with a task is a part, holds whole rules only, and lists the ids of the rules it left out.
- With `memoryd -verified-only` the service serves only what the record marks as verified and says how much it kept
  back. The mark is the owner's; Coa never sets it.
- Rank is relevance alone. Age never hides a note, and lowers its rank only when the service is started
  with `memoryd -age-ranking`.
- The git reader stamps nothing as verified.
- `remember` (off unless the service is started with an inbox) writes a proposal file for the owner to review.
  It is not searched and never becomes part of the record by itself.

Does not hold yet:

- Coa serves the generation it was last given. A change in the record reaches Coa only when a new export is
  published. Every answer names its generation, but nothing yet compares it with the record's latest.
- Review and expiry dates in a note's front matter (`review_by`, `valid_until`) are not read.
- In a rules pack, a body line that starts with "### " gets one more "#" and a body line that starts with
  "Source:" gets "> " in front, without the pack saying so.
