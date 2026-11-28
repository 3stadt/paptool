# Papyrus Autor `.pap` format (as reverse-engineered)

Based on five files saved by Papyrus Autor 12.05d Win64 (2026-11). "Confirmed" means
it is verified against all samples; "assumed" means it fits the samples but
has not been tested further.

## Primitives

- **VLQ**: big-endian base-128 number; high bit = more bytes follow.
  Written padded in places (`80 7A` = 122).
- **Papyrus string**: ASCII bytes; `0x1E` = space; any byte ≥ 0x80 starts a
  VLQ code point (`81 5C` = U+00DC Ü, `C0 13` = U+2013 –, `C0 1C` = “).

## Container (confirmed)

```
"PAP1" + 6 header bytes
repeat: tag[4] + uint32 LE length + payload
```

The last chunk is `#XOR`: a uint32 LE value equal to the XOR of all LE uint32
lanes, keyed by absolute file offset, over the 10-byte header plus every chunk
payload. Chunk headers (tag + length) and the `#XOR` payload are excluded.
There is no seed.

| Chunk | Content |
|---|---|
| `#STA` | uint32 LE save time (Unix) at +8, edit counter at +0x24 |
| `#AUT` | author name |
| `FONT` | font table (`09 "Open Sans"`, `82 27 0B "EB Garamond"`, …); VLQ handles |
| `RTAG` | paragraph style table (see below) |
| `OBJC` | **all text**: page frames, headers/footers, comments |
| `#SBD` / `#SBM` | storyboard: VLQ length + XML (Papyrus string), notes as Qt rich-text HTML; `#SBM` looks like a second copy |
| `#JSN` | uint32 length, VLQ size, zlib JSON (StyleWizard settings) |
| `DPIC` | picture table; the only place image paths (`Pictures/….jpg`, VLQ-length Papyrus string) are stored, in the same order as the pictures in `OBJC` (seen with two). Images are linked, not embedded |
| `#LNK`, `#HYL`, `#CDB` | linked files (character database `.pb`, archives) |
| `%DIC` | user dictionary words |

## RTAG (confirmed on 2 files)

VLQ highest style ID, then a slot table starting at ID 0. A `0x00` byte is an
empty (deleted) slot. An entry is `0x01` + 24 bytes of fields + VLQ-length
name + VLQ-length numbering template + VLQ-length attribute block. The highest
slot ID equals the header value. Entry byte 8 holds the next style's ID
(headings → 17 = Standard).

## OBJC (confirmed)

A chain of `VLQ length + payload` records covering the chunk exactly.

- **Object record** (payload starts `0x03`): VLQ kind at byte 1, uint32 LE
  object ID at 0x28. Kind `0x20` = text frame: a page of the main flow
  (144 bytes) or a table cell (162 bytes); `0x204` = comment, `0x00` =
  header/footer frame. The line records that follow belong to that object.
  uint32 LE page number at 0x2c; uint32 LE counts of floating objects
  (pictures) on the frame at 0x50 and 0x54 (left- and right-floating,
  presumably: the left picture was counted at 0x50, the right one at 0x54).
- **Floating object data**: directly after a frame object record come
  (count at 0x50 + count at 0x54) blocks of uint32 LE length + payload,
  *outside* the VLQ record chain (seen: 32 bytes, geometry presumably).
  Skipping them is required to keep the chain in sync.
- **Picture record** (payload starts `0x04`, seen with kind `0x58`): same
  header layout as object records (ID at 0x28, page at 0x2c); comes after
  the lines and table cells of the page frame it floats on. The text
  anchors it with attribute 0x180. The picture records' order matches the
  `DPIC` paths' order; no ID links them.
- **Table**: each row is a paragraph of the main flow holding a 0x183 blob
  (see below). The cells are kind `0x20` frames (162-byte records) after the
  page's lines, each with its own line records; only the row blobs tell them
  apart from page frames.
- **Line record** (one per *displayed* line): flags byte, a VLQ `h`, then
  `4 + popcount(h)` more VLQ layout values (popcount rule assumed), then the
  text stream.
  - flags `0x80` = first line of a paragraph, `0x01` = wraps to next line
    (the space is not stored), `0x02` = automatic hyphenation (hyphen not
    stored), low bits `7` seen before a page break.

### Text stream

| Bytes | Meaning |
|---|---|
| `01`–`1D` + VLQ | attribute (`01` size ×320, `09` font handle, `03`/`04` character format bits on/off, `0C` character link on/off, `0D` field on/off) |
| `00 id` + VLQ | extended attribute 0x1id |
| ext. id ≥ 0x80, or 0x60 | VLQ = blob length, blob follows |
| `1E` | space |
| `1F` | tab (assumed) |
| `20`–`7F` | ASCII |
| ≥ `80` | VLQ code point |

Attributes are **state changes**: they hold until changed, across paragraphs.

Character format bits (`03 v` sets the bits in v, `04 v` clears them):
`0x01` bold, `0x04` italic, `0x08` underline (confirmed against Papyrus'
HTML export), `0x20000` ghost text (shown grey in Papyrus, left out of its
exports). Other bits not seen yet. Earlier versions of this file read
`03`/`04` as table-of-contents markers; that was wrong.

Known extended attributes:

| ID | Meaning |
|---|---|
| 0x124 | paragraph style ID (→ RTAG) |
| 0x121 | paragraph alignment (`3` seen on a right-aligned paragraph; not decoded further) |
| 0x148 | paragraph last-modified, Unix seconds |
| 0x156 | highlight ("Markierung"): `88 83 FF 7F` = 0x100FFFF seen for yellow (flag 0x1000000 + BGR colour, assumed); `0` = off |
| 0x160 | blob: tab stops |
| 0x180 | blob: anchored object; uint32 LE object ID first (comments, pictures) |
| 0x183 | blob: table row; uint16 LE column count at 8, uint16 LE row number (from 1) at 10, then the cells' frame object IDs as uint32 LE, one per column, at the end |
| 0x184 | blob: character-database link (display text follows inline) |
| 0x185 | blob: bookmark; 4 bytes (zero), name, `0x00` |
| 0x187 | blob: field definition: 4 bytes, `0x01`, name (`DOC_TITLE`, `AUTHOR()`, `NUMREF_WITH_PAGE(bookmark)`, …), `0x01`, …; display text follows inline until `0D 00`. `…REF…(name)` is a cross-reference to a bookmark |
| 0x18A | blob: chapter/scene card, fields split by `0x01`: title, type (`micro`), timestamp, …, synopsis terminated by `0x02`, …, UUID. Empty title = chapter |
| 0x1A9 | blob: cached auto-numbering text ("1 – "; a list bullet is `•` + `0x1C`) |

## Open questions

- Meaning of most layout header values and of many attributes (0x121, 0x140–0x146, 0x149, 0x152/0x153, 0x1C/0x1D, …).
- Whether real hyphens at a line break are flagged differently (paptool
  joins `…-` + next line without a space).
- Footnotes, index entries, hyperlinks to URLs, merged table cells: not yet
  seen in a sample.
- How a picture record links to its `DPIC` entry, if not by order.
- The rest of the 0x183 table-row header (`80 1B`, `07 00`, `0C 00`).
- Why the `RTAG` header occasionally has gaps (deleted styles is the guess).
