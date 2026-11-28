# paptool

Read [Papyrus Autor](https://www.papyrus.de/) `.pap` files from the command
line: export the manuscript as Markdown or plain text, list chapters and
scenes with their synopses, and pull out comments and storyboard notes.

paptool only reads files and never changes them. It is a single binary with
no dependencies, so it works well in scripts. You can use it, for example,
to put a manuscript under version control, feed it to other tools, or read
it on a machine without Papyrus.

> paptool is an independent project, not affiliated with or endorsed by
> Papyrus Software. The file format was reverse-engineered from files saved
> by Papyrus Autor 12, see [FORMAT.md](FORMAT.md).

paptool was developed with [Claude Code](https://claude.com/claude-code),
Anthropic's AI coding assistant.

## Download

Ready-made binaries are on the
[releases page](https://github.com/3stadt/paptool/releases/latest). Unpack
the archive and run `paptool` (or `paptool.exe`):

| System | Download |
|---|---|
| Windows (64-bit) | [paptool_windows_amd64.zip](https://github.com/3stadt/paptool/releases/latest/download/paptool_windows_amd64.zip) |
| macOS, Apple Silicon | [paptool_darwin_arm64.tar.gz](https://github.com/3stadt/paptool/releases/latest/download/paptool_darwin_arm64.tar.gz) |
| macOS, Intel | [paptool_darwin_amd64.tar.gz](https://github.com/3stadt/paptool/releases/latest/download/paptool_darwin_amd64.tar.gz) |
| Linux (64-bit) | [paptool_linux_amd64.tar.gz](https://github.com/3stadt/paptool/releases/latest/download/paptool_linux_amd64.tar.gz) |

These links always point to the newest release. The binaries are not
signed, so macOS and Windows may warn about an unknown developer.

## Releases

Pushing a tag that starts with `v` builds and publishes a release
automatically ([workflow](.github/workflows/release.yml)):

```sh
git tag v1.0.0
git push origin v1.0.0
```

GitHub Actions builds the four binaries above and attaches them to a new
release, with release notes generated from the commits.

## Build from source

You need [Go](https://go.dev/dl/) 1.24 or newer.

```sh
go build -o paptool .          # Windows: go build -o paptool.exe .
```

To build for another system, set `GOOS` and `GOARCH`, for example
`GOOS=darwin GOARCH=arm64 go build -o paptool .`

## Usage

```
paptool <command> [options] file.pap
```

| Command    | Output |
|------------|--------|
| `md`       | Markdown: headings, scene titles, formatting, pictures, tables, lists, links, comments as numbered notes |
| `text`     | plain text, one paragraph per line |
| `outline`  | chapters › scenes › synopses |
| `comments` | all comments |
| `notes`    | sticky notes from the storyboard |
| `styles`   | paragraph style table (ID → name) |
| `chunks`   | the file's chunks with offsets and sizes |
| `verify`   | checks the file's checksum, exits with 1 on a mismatch |
| `help`     | usage summary |

Options for `md` and `text`:

| Option         | Effect |
|----------------|--------|
| `--synopsis`   | include each scene's synopsis (`md`, as a quote below the scene title) or a `[Szene: …]` marker (`text`) |
| `--nocomments` | leave comments out |
| `--times`      | show when each paragraph was last changed (`md`: as an HTML comment) |
| `--ghost`      | keep ghost text: in Markdown as a ` ```ghost ` code block (or inline code within a paragraph), in plain text as normal text. By default it is left out, as in Papyrus' own exports |

Options can come before or after the file name. Output goes to standard
output, and warnings go to standard error.

### Examples

```sh
paptool md Gemma.pap > Gemma.md                  # export the manuscript
paptool md --synopsis --nocomments Gemma.pap     # with synopses, without comments
paptool outline Gemma.pap                        # chapter and scene overview
paptool text Gemma.pap | wc -w                   # word count
```

## What the Markdown export contains

| In Papyrus | In Markdown |
|---|---|
| Book title style | `# Title` |
| Chapter (chapter card, *Kapitel* / *Überschrift* styles) | `## 1 – Chapter` (including numbering) |
| Scene card | `### Scene title`, plus the synopsis as `> quote` with `--synopsis` |
| Bold / italic | `**bold**` / `*italic*` |
| Underline | `<u>underlined</u>` |
| Marked text (highlight) | `==marked==` |
| Ghost text | left out; with `--ghost` a ` ```ghost ` code block, or `` `inline code` `` within a paragraph |
| Picture | `![](Pictures/image.jpg)` where it is anchored in the text |
| Table | Markdown table; its first row becomes the header row |
| Bulleted list | `- item` |
| Bookmark | `<a id="name"></a>` |
| Cross-reference to a bookmark | `[1 – auf Seite 5](#name)`, with the text Papyrus displays |
| Comment | superscript number linking to a numbered list at the end, with a link back (`<sup>[1](#kommentar-1)</sup>`). Plain anchor links instead of footnote syntax `[^1]`, so they also work in previews without footnote support, such as VS Code's |
| `>>> Szeneninhalt <<<` (empty-scene placeholder) | `` `>>> Szeneninhalt <<<` `` |

Headers, footers, page layout and paragraph alignment are left out.

`==marked==` is an extension that Obsidian, Typora and many other editors
show as a highlight. Viewers without it (GitHub, for example) show the
equals signs as they are.

Papyrus links pictures rather than embedding them. The path in the export
is the one Papyrus stored, usually relative to the `.pap` file, and the
image file itself is not copied.

## Limitations

- Tested with files from Papyrus Autor 12.05d Win64 only.
- Not decoded yet: footnotes, index entries, links to web addresses, merged
  table cells, and character formats other than those listed above. Their
  text is still exported, just without the formatting.
- With several pictures in one document, paptool assumes they appear in the
  same order as in Papyrus' picture table. If the counts don't match, it
  prints a warning.

If a file fails to export or the output looks wrong, the most helpful thing
to send is a small `.pap` file that shows the problem, together with
Papyrus' own HTML export of it.

## File format

[FORMAT.md](FORMAT.md) documents what is known about the `.pap` format, and
which parts are confirmed and which are only assumed.

## License

MIT, see [LICENSE](LICENSE).
