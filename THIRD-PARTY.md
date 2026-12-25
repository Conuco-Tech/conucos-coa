# Third-party software in Coa

Coa's programs are built from Coa's own code, the Go standard library, and the modules below. The exact
versions in a given build are listed in that archive's `MANIFEST.txt`.

| Module | Used for | Licence |
|---|---|---|
| Go standard library and runtime | everything | BSD 3-Clause |
| modernc.org/sqlite and its modernc.org support modules (libc, mathutil, memory) | SQLite store, in pure Go | BSD 3-Clause; SQLite itself is public domain |
| github.com/jackc/pgx/v5, pgpassfile, pgservicefile | Postgres store, read-only | MIT |
| golang.org/x/sys, golang.org/x/text | support for the above | BSD 3-Clause |
| github.com/google/uuid | support for the above | BSD 3-Clause |
| github.com/dustin/go-humanize, github.com/mattn/go-isatty, github.com/ncruces/go-strftime | support for the above | MIT |
| github.com/remyoudompheng/bigfft | support for the above | BSD 3-Clause |

The licence text of each module, copied from the exact version in the build, is in `licenses/`. The table was
checked against those copies on 2026-12-23. It has not been read by a lawyer, which is required before the
first public release.

The git reader runs the `git` program already installed on the machine; Coa does not include or modify it.
The embedding server and its model are yours; Coa does not include one.
