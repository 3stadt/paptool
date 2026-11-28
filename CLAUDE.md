# paptool

Go CLI that reads Papyrus Autor `.pap` files (read-only) and exports Markdown,
plain text, an outline, comments and storyboard notes. The format is
reverse-engineered; there is no official spec.

## Layout

- `main.go`: the whole program, standard library only (keep it that way).
  Sections: container → primitives → styles (RTAG) → text stream (OBJC) →
  storyboard → rendering → CLI.
- `FORMAT.md`: the format as known so far, marked "confirmed" or "assumed".
  Update it whenever decoding learns something new.
- `README.md`: user docs, including a table mapping each Papyrus element to
  its Markdown output. Update it with every user-visible change.
- `Gemma.pap` + `Gemma.html`: sample file and Papyrus' own HTML export of it,
  the reference for correct output. The user extends the sample when adding
  features. Images next to it are the linked pictures.

## Workflow

- Build/check: `go build -o paptool.exe .`, `go vet .`, `gofmt -l .`. There
  are no tests in the repo; verify by running `md`, `text`, `outline`,
  `comments` (with and without options) on `Gemma.pap` and comparing against
  `Gemma.html`. For refactors, diff output against a build of the previous
  version.
- For format analysis, dump chunks and write throwaway scripts in the
  scratchpad, not the repo.
- Tested only with Papyrus Autor 12.05d Win64 (the README says so; the format
  seems unchanged since 11).

## Decoding pitfalls

- OBJC is a VLQ-length record chain, but frame records (`0x03`) are followed
  by floating-object blocks *outside* the chain: count = u32 at 0x50 + u32 at
  0x54. Missing either one breaks the chain ("broken record chain",
  "overruns chunk").
- `03`/`04` attributes set/clear character format bits (bold 1, italic 4,
  underline 8, ghost 0x20000), not headings. Attributes are state changes
  that persist across paragraphs.
- Table cells are kind 0x20 frames like pages; only the 0x183 row blobs tell
  them apart, so `decode` runs twice when a document has tables.
- Pictures (`0x04` records) map to `DPIC` paths by order only.

## Output decisions (agreed with the user)

- CLI options use double dashes (`--synopsis`, `--nocomments`, `--times`,
  `--ghost`); they may come before or after the file.
- `>>> Szeneninhalt <<<` (empty-scene placeholder) → inline code.
- Comments → `<sup>[n](#kommentar-n)</sup>` plus a numbered list at the end
  with back links. Not `[^n]` footnotes: VS Code's preview doesn't link them.
- Ghost text is dropped by default (like Papyrus' export); with `--ghost`
  whole paragraphs become a ` ```ghost ` block, partial runs inline code.
- Underline → `<u>`, highlight → `==…==`, bookmarks → `<a id>`, cross-refs →
  `[text](#bookmark)`, tables → first row as header, bullets → `- `.
  Paragraph alignment is not exported. Text that would start a Markdown
  block (`1. Auflage`) is escaped.

## Gotchas

- `usageText` is a raw string literal: no backticks in the help text.
- On Windows/Git Bash, Python heredocs that write Go source mangle `\n`
  escapes; use the Edit tool for such lines.
- License: MIT, "3stadt". Keep the user's email out of files and commits.
