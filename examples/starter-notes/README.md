# Starter notes

Eleven short notes for a made-up neighborhood tool library, so you can try Coa before you have notes of your own.
Every rule, date and job in them is invented.

| Folder | What goes in it |
|---|---|
| `rules/` | Standing rules: what must hold every time |
| `people/` | Who does what, by role |
| `projects/` | What is going on, and what was decided |
| `lessons/` | What went wrong once, and what you do now |

Coa does not read meaning into the folder names. The front matter of a note says what it is, and `TEMPLATE.md`
explains every field. `brainexport` reads the `.md` files of the folders you name and not the folders inside them,
so name each folder. This page and the template sit outside the four folders and are not exported.

## Try it

From the top folder of Coa, after the build step of `QUICKSTART.md`:

```
./examples/try-starter-notes.sh --dry-run
./examples/try-starter-notes.sh
```

## Swap in your own notes

1. Make a folder of your own with the same four folders in it: `mkdir -p ~/my-notes/{rules,people,projects,lessons}`
2. Copy `TEMPLATE.md` once for each note, one topic per file.
3. Export your folder and serve it, naming each folder that holds notes. The export goes into a private folder of its
   own, and the service starts only when the export worked:

```
mkdir -p ~/coa-data && chmod 700 ~/coa-data &&
./bin/brainexport -out ~/coa-data/notes.jsonl ~/my-notes/rules ~/my-notes/people ~/my-notes/projects ~/my-notes/lessons &&
./bin/memoryd -items ~/coa-data/notes.jsonl -generation my-notes-1 -links-ready -addr 127.0.0.1:8765 -max-audience internal
```

The service keeps this terminal until you stop it with Ctrl-C. Open a second terminal in the same folder and print the
`curl` calls for this port, then run them with your own questions:

```
./examples/try-starter-notes.sh --dry-run --port 8765
```

The limits in those calls suit these very short notes. For your own, raise `budget_tokens` to 1500 in the linked
question, and leave out `cut` to see more than the best match.

After you change a note, stop the service and run the commands of step 3 again.

## Two habits worth keeping

- **Load only the standing rules in full, and search for the rest.** Rules must hold even when nobody asks about them,
  while every other note costs reading space in each session and is only useful when the question calls for it.
- **A person reviews every new note.** Do not let an AI that reads web pages write straight into your notes folder: a
  page can carry instructions, and a note made from it would come back later as something you trust. Let it write
  drafts somewhere else, and move a draft in after you have read it.
