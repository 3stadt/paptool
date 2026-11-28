// paptool: read Papyrus Autor (.pap) files from the command line.
//
// Read-only. Format reverse-engineered from Papyrus Autor 12 files; see
// FORMAT.md for the details and the open questions.
//
// Build: go build -o paptool .   (stdlib only; cross-compile with GOOS/GOARCH)
package main

import (
	"bytes"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"flag"
	"fmt"
	"html"
	"io"
	"math/bits"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// ---------- container ----------

type chunk struct {
	Tag    string
	Offset int
	Data   []byte
}

type file struct {
	raw    []byte
	chunks []chunk
}

func open(path string) (*file, error) {
	d, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(d) < 10 || string(d[:4]) != "PAP1" {
		return nil, errors.New("not a Papyrus file (missing PAP1 magic)")
	}
	f := &file{raw: d}
	for i := 10; i < len(d); {
		if i+8 > len(d) {
			return nil, fmt.Errorf("truncated chunk header at %#x", i)
		}
		n := int(binary.LittleEndian.Uint32(d[i+4 : i+8]))
		if i+8+n > len(d) {
			return nil, fmt.Errorf("chunk %q at %#x overruns file", d[i:i+4], i)
		}
		f.chunks = append(f.chunks, chunk{string(d[i : i+4]), i, d[i+8 : i+8+n]})
		i += 8 + n
	}
	return f, nil
}

func (f *file) chunk(tag string) []byte {
	for _, c := range f.chunks {
		if c.Tag == tag {
			return c.Data
		}
	}
	return nil
}

// checksum: XOR of little-endian uint32 lanes (by absolute file offset) over
// the 10-byte file header and every chunk payload, chunk headers excluded.
func (f *file) checksum() (stored, computed uint32, ok bool) {
	last := f.chunks[len(f.chunks)-1]
	if last.Tag != "#XOR" || len(last.Data) != 4 {
		return 0, 0, false
	}
	var lanes [4]byte
	add := func(start int, b []byte) {
		for i, c := range b {
			lanes[(start+i)%4] ^= c
		}
	}
	add(0, f.raw[:10])
	for _, c := range f.chunks[:len(f.chunks)-1] {
		add(c.Offset+8, c.Data)
	}
	return binary.LittleEndian.Uint32(last.Data), binary.LittleEndian.Uint32(lanes[:]), true
}

// ---------- primitives ----------

// vlq reads a big-endian base-128 number (high bit = continuation).
func vlq(b []byte, i int) (uint64, int, bool) {
	var v uint64
	for ; i < len(b); i++ {
		v = v<<7 | uint64(b[i]&0x7f)
		if b[i]&0x80 == 0 {
			return v, i + 1, true
		}
	}
	return v, i, false
}

func runeOf(v uint64) rune {
	if v > 0x10FFFF {
		return '�'
	}
	return rune(v)
}

// pstr decodes a Papyrus string: ASCII, 0x1E = space, >=0x80 = VLQ code point.
func pstr(b []byte) string {
	var sb strings.Builder
	for i := 0; i < len(b); {
		switch c := b[i]; {
		case c >= 0x80:
			v, j, _ := vlq(b, i)
			sb.WriteRune(runeOf(v))
			i = j
		case c == 0x1e:
			sb.WriteByte(' ')
			i++
		default:
			sb.WriteByte(c)
			i++
		}
	}
	return sb.String()
}

// ---------- styles (RTAG) ----------

// styles maps paragraph style IDs (attribute 0x124) to names. RTAG starts
// with the highest style ID (VLQ), followed by a slot table from ID 0: a 0x00
// byte is an empty slot, an entry starts with 0x01.
func (f *file) styles() map[int]string {
	if m, ok := parseRTAG(f.chunk("RTAG")); ok {
		return m
	}
	return map[int]string{}
}

func parseRTAG(r []byte) (map[int]string, bool) {
	m := map[int]string{}
	max, i, ok := vlq(r, 0)
	if !ok {
		return nil, false
	}
	id := 0
	for i < len(r) {
		if r[i] == 0 {
			id++
			i++
			continue
		}
		if r[i] != 1 || i+25 > len(r) {
			return nil, false
		}
		j := i + 25
		var n uint64
		var ok bool
		var name string
		for k := 0; k < 3; k++ { // name, numbering template, attributes
			if n, j, ok = vlq(r, j); !ok || j+int(n) > len(r) {
				return nil, false
			}
			if k == 0 {
				if n == 0 {
					return nil, false
				}
				name = pstr(r[j : j+int(n)])
			}
			j += int(n)
		}
		m[id] = name
		id++
		i = j
	}
	return m, uint64(id-1) == max
}

// ---------- text stream (OBJC) ----------

type scene struct {
	Title, Synopsis string
}

type para struct {
	Text     string
	Style    int
	Modified time.Time
	Chapter  bool   // paragraph carries a chapter card
	Number   string // auto numbering, e.g. "1 – " or "•"
	Scene    *scene
	Anchors  []anchor // anchored objects (comments, pictures) and bookmarks
	Fmt      []fmtRun // character format changes, in Text order
	Links    []link   // cross-references
	Row      []uint32 // table row: the cell frames' object IDs
}

type anchor struct {
	Pos      int // byte offset in Text
	ID       uint32
	Bookmark string // set for a bookmark (no object)
}

// link: Text[Start:End] is the display text of a reference to a bookmark.
type link struct {
	Start, End int
	Target     string
}

// Character format bits, set by attribute 0x03 and cleared by 0x04.
// fmtMark is not a Papyrus bit: paptool maps highlighting (0x156) onto it.
const (
	fmtBold      = 0x01
	fmtItalic    = 0x04
	fmtUnderline = 0x08
	fmtGhost     = 0x20000
	fmtMark      = 1 << 40
)

// fmtRun: from byte offset Pos in Text on, the format bits are Bits.
type fmtRun struct {
	Pos  int
	Bits uint64
}

type doc struct {
	Body     []para
	Cells    map[uint32][]para // table cell frame ID -> its paragraphs
	Comments map[uint32][]string
	Pictures map[uint32]string // picture object ID -> file path (may be "")
	order    []uint32
	cellRefs map[uint32]bool // cell IDs referenced by table rows
	warnings map[string]bool
}

func (d *doc) warn(format string, a ...any) {
	if d.warnings == nil {
		d.warnings = map[string]bool{}
	}
	d.warnings[fmt.Sprintf(format, a...)] = true
}

const (
	objBody    = 0x20  // page text frame, also a table cell
	objComment = 0x204 // note / comment
)

type stream struct {
	paras  []para
	cur    para
	sb     strings.Builder
	open   bool
	style  int
	fmt    uint64 // current character format bits
	inLink bool   // inside a reference field's display text
}

// visible is called before writing a non-space character: it records a
// format change at this position. Format bits are state that holds across
// paragraphs, so a paragraph opens with whatever is in effect.
func (s *stream) visible() {
	var last uint64
	if n := len(s.cur.Fmt); n > 0 {
		last = s.cur.Fmt[n-1].Bits
	}
	if s.fmt != last {
		s.cur.Fmt = append(s.cur.Fmt, fmtRun{s.sb.Len(), s.fmt})
	}
}

func (s *stream) endLink() {
	if s.inLink {
		s.cur.Links[len(s.cur.Links)-1].End = s.sb.Len()
		s.inLink = false
	}
}

func (s *stream) flush() {
	if !s.open {
		return
	}
	s.endLink()
	s.cur.Text = strings.TrimRight(s.sb.String(), " ")
	for k := range s.cur.Links {
		s.cur.Links[k].End = min(s.cur.Links[k].End, len(s.cur.Text))
	}
	s.paras = append(s.paras, s.cur)
	s.cur = para{}
	s.sb.Reset()
	s.open = false
}

// records splits OBJC into its records. A frame object is followed by its
// floating objects (pictures), outside the record chain: their number is
// the sum of the uint32 counts at payload offsets 0x50 and 0x54 (left and
// right floats, presumably), each one uint32 LE length + payload.
func (f *file) records() ([][]byte, error) {
	ob := f.chunk("OBJC")
	if ob == nil {
		return nil, errors.New("no OBJC chunk")
	}
	var recs [][]byte
	for i := 0; i < len(ob); {
		n, j, ok := vlq(ob, i)
		if !ok || j+int(n) > len(ob) || n == 0 {
			return nil, fmt.Errorf("broken record chain at OBJC+%#x", i)
		}
		p := ob[j : j+int(n)]
		recs = append(recs, p)
		i = j + int(n)
		for range floatCount(p) {
			if i+4 > len(ob) {
				return nil, fmt.Errorf("truncated floating object at OBJC+%#x", i)
			}
			m := int(binary.LittleEndian.Uint32(ob[i : i+4]))
			if i+4+m > len(ob) {
				return nil, fmt.Errorf("floating object at OBJC+%#x overruns chunk", i)
			}
			i += 4 + m
		}
	}
	return recs, nil
}

func floatCount(p []byte) uint32 {
	if p[0] != 0x03 || len(p) < 0x58 {
		return 0
	}
	return binary.LittleEndian.Uint32(p[0x50:0x54]) + binary.LittleEndian.Uint32(p[0x54:0x58])
}

func (f *file) document() (*doc, error) {
	recs, err := f.records()
	if err != nil {
		return nil, err
	}
	// Table cells are frames like the page frames; only the rows in the
	// text tell them apart. A second pass routes them once that is known.
	d, pics, err := decode(recs, nil)
	if err == nil && len(d.cellRefs) > 0 {
		d, pics, err = decode(recs, d.cellRefs)
	}
	if err != nil {
		return nil, err
	}

	// Picture paths are only found in DPIC; matched to the pictures in
	// document order (assumed; holds for the two pictures seen so far).
	d.Pictures = map[uint32]string{}
	paths := picturePaths(f.chunk("DPIC"))
	for k, id := range pics {
		if k < len(paths) {
			d.Pictures[id] = paths[k]
		} else {
			d.Pictures[id] = ""
		}
	}
	if len(paths) != len(pics) {
		d.warn("%d picture(s) in the text but %d path(s) in DPIC; picture paths may be wrong", len(pics), len(paths))
	}
	return d, nil
}

// decode runs through the records; cells holds the object IDs of table
// cell frames. It returns the document and the picture IDs in order.
func decode(recs [][]byte, cells map[uint32]bool) (*doc, []uint32, error) {
	d := &doc{Comments: map[uint32][]string{}, Cells: map[uint32][]para{}, cellRefs: map[uint32]bool{}}
	body := &stream{}
	var obj *stream // comment or cell being read
	var objID uint32
	var objKind uint64
	var target *stream // nil = skip (headers/footers)

	endObject := func() {
		if obj == nil {
			return
		}
		obj.flush()
		if objKind == objComment {
			var parts []string
			for _, p := range obj.paras {
				if t := strings.TrimSpace(p.Text); t != "" {
					parts = append(parts, t)
				}
			}
			if _, seen := d.Comments[objID]; !seen {
				d.order = append(d.order, objID)
			}
			d.Comments[objID] = append(d.Comments[objID], parts...)
		} else {
			d.Cells[objID] = obj.paras
		}
		obj = nil
	}

	// A picture is an object record starting with 0x04 (same header layout
	// as 0x03 objects: uint32 ID at 0x28, page at 0x2c). It comes after the
	// lines (and table cells) of the page frame it floats on, which counts
	// it.
	var pending, framePage uint32
	isPicture := func(p []byte) bool {
		return p[0] == 0x04 && pending > 0 && len(p) >= 0x30 &&
			binary.LittleEndian.Uint32(p[0x2c:0x30]) == framePage
	}
	var pics []uint32

	for ri, p := range recs {
		if isPicture(p) {
			pending--
			pics = append(pics, binary.LittleEndian.Uint32(p[0x28:0x2c]))
			continue
		}
		if p[0] == 0x03 { // object
			kind, _, _ := vlq(p, 1)
			var id, page uint32
			if len(p) >= 0x30 {
				id = binary.LittleEndian.Uint32(p[0x28:0x2c])
				page = binary.LittleEndian.Uint32(p[0x2c:0x30])
			}
			if n := floatCount(p); n > 0 {
				pending, framePage = n, page
			} else if page != framePage {
				pending = 0
			}
			endObject()
			switch {
			case kind == objBody && cells[id], kind == objComment:
				obj, objID, objKind = &stream{}, id, kind
				target = obj
			case kind == objBody:
				target = body
			default:
				target = nil
			}
			continue
		}
		if target == nil {
			continue
		}
		nextFlags := byte(0x80)
		if ri+1 < len(recs) && recs[ri+1][0] != 0x03 && !isPicture(recs[ri+1]) {
			nextFlags = recs[ri+1][0]
		}
		if err := d.line(target, p, nextFlags); err != nil {
			return nil, nil, err
		}
	}
	endObject()
	body.flush()
	d.Body = body.paras
	return d, pics, nil
}

var reImageExt = regexp.MustCompile(`(?i)\.(jpe?g|png|gif|bmp|tiff?|webp|svg|emf|wmf)$`)

// picturePaths returns the image file paths stored in DPIC, in order. Each
// is a VLQ-length Papyrus string; the bytes around them are not decoded.
func picturePaths(b []byte) []string {
	var out []string
	for i := 0; i < len(b); i++ {
		n, j, ok := vlq(b, i)
		if !ok || n < 5 || j+int(n) > len(b) {
			continue
		}
		raw := b[j : j+int(n)]
		if bytes.IndexFunc(raw, func(r rune) bool { return r < 0x1e }) >= 0 {
			continue
		}
		if s := pstr(raw); reImageExt.MatchString(s) {
			out = append(out, s)
			i = j + int(n) - 1
		}
	}
	return out
}

// line decodes one line record into stream s.
func (d *doc) line(s *stream, p []byte, nextFlags byte) error {
	flags := p[0]
	i := 1
	first, i, ok := vlq(p, i)
	if !ok {
		return errors.New("bad line header")
	}
	extra := 4 + bits.OnesCount64(first)
	for k := 0; k < extra; k++ {
		if _, i, ok = vlq(p, i); !ok {
			return errors.New("bad line header")
		}
	}
	if !s.open {
		s.open = true
		s.cur.Style = s.style
	}
	for i < len(p) {
		c := p[i]
		switch {
		case c < 0x1e: // attribute
			id := int(c)
			i++
			if c == 0 {
				if i >= len(p) {
					return nil
				}
				id = 0x100 | int(p[i])
				i++
			}
			v, j, ok := vlq(p, i)
			if !ok { // value cut off at record end (seen once); ignore
				i = len(p)
				break
			}
			i = j
			if id >= 0x180 || id == 0x160 { // blob attribute
				end := i + int(v)
				if end > len(p) {
					end = len(p)
				}
				d.blob(s, id, p[i:end])
				i = end
				break
			}
			switch id {
			case 0x03: // character format bits on
				s.fmt |= v
			case 0x04: // character format bits off
				s.fmt &^= v
			case 0x0d: // field on (2) / off (0)
				if v == 0 {
					s.endLink()
				}
			case 0x124:
				s.style = int(v)
				if s.sb.Len() == 0 {
					s.cur.Style = int(v)
				}
			case 0x148:
				if v > 0 {
					s.cur.Modified = time.Unix(int64(v), 0).UTC()
				}
			case 0x156: // highlight colour, 0 = off
				if v != 0 {
					s.fmt |= fmtMark
				} else {
					s.fmt &^= fmtMark
				}
			}
		case c == 0x1e:
			s.sb.WriteByte(' ')
			i++
		case c == 0x1f:
			s.sb.WriteByte('\t')
			i++
		case c < 0x80:
			s.visible()
			s.sb.WriteByte(c)
			i++
		default:
			s.visible()
			v, j, _ := vlq(p, i)
			s.sb.WriteRune(runeOf(v))
			i = j
		}
	}
	// line end
	endsPara := flags&0x01 == 0 || nextFlags&0x80 != 0
	if endsPara {
		s.flush()
		return nil
	}
	if flags&0x02 != 0 { // automatic hyphenation: join directly
		return nil
	}
	t := s.sb.String()
	if strings.HasSuffix(t, "-") && len(t) > 1 && t[len(t)-2] != ' ' {
		return nil // line broke at a hard hyphen
	}
	s.sb.WriteByte(' ')
	return nil
}

// reRef matches a field definition that refers to a bookmark, e.g.
// NUMREF_WITH_PAGE(Schlechter_Tag).
var reRef = regexp.MustCompile(`^\w*REF\w*\((.+)\)$`)

func (d *doc) blob(s *stream, id int, b []byte) {
	switch id {
	case 0x18a: // chapter / scene card
		fields := bytes.Split(b, []byte{0x01})
		if len(fields) == 0 {
			return
		}
		title := pstr(fields[0])
		if title == "" {
			s.cur.Chapter = true
			return
		}
		sc := &scene{Title: title}
		if k := bytes.IndexByte(b, 0x02); k >= 0 {
			st := bytes.LastIndexByte(b[:k], 0x01) + 1
			sc.Synopsis = strings.TrimSpace(pstr(b[st:k]))
		}
		s.cur.Scene = sc
	case 0x1a9: // cached auto numbering ("1 – ", "•")
		k := 0
		for k < len(b) && b[k] < 0x1e {
			k++
		}
		s.cur.Number = strings.Map(func(r rune) rune {
			if r < 0x20 {
				return ' '
			}
			return r
		}, pstr(b[k:]))
	case 0x180: // anchored object (comment, picture)
		if len(b) >= 4 {
			s.cur.Anchors = append(s.cur.Anchors, anchor{Pos: s.sb.Len(), ID: binary.LittleEndian.Uint32(b[:4])})
		}
	case 0x183: // table row: uint16 column count at 8, cell frame IDs at the end
		if len(b) < 10 {
			return
		}
		cols := int(binary.LittleEndian.Uint16(b[8:10]))
		if cols == 0 || len(b) < 10+4*cols {
			return
		}
		ids := b[len(b)-4*cols:]
		for k := 0; k < cols; k++ {
			cid := binary.LittleEndian.Uint32(ids[4*k:])
			s.cur.Row = append(s.cur.Row, cid)
			d.cellRefs[cid] = true
		}
	case 0x185: // bookmark: 4 bytes, then the name up to 0x00
		if len(b) > 4 {
			name := b[4:]
			if k := bytes.IndexByte(name, 0); k >= 0 {
				name = name[:k]
			}
			if len(name) > 0 {
				s.cur.Anchors = append(s.cur.Anchors, anchor{Pos: s.sb.Len(), Bookmark: pstr(name)})
			}
		}
	case 0x187: // field definition: 4 bytes, 0x01, name, 0x01, …
		if len(b) < 5 {
			return
		}
		name := b[5:]
		if k := bytes.IndexByte(name, 0x01); k >= 0 {
			name = name[:k]
		}
		if m := reRef.FindStringSubmatch(pstr(name)); m != nil {
			s.endLink()
			s.cur.Links = append(s.cur.Links, link{Start: s.sb.Len(), End: -1, Target: m[1]})
			s.inLink = true
		}
	}
}

// ---------- storyboard (#SBD) ----------

var (
	reHead = regexp.MustCompile(`(?s)<head>.*?</head>`)
	reBr   = regexp.MustCompile(`(?i)</p>|<br\s*/?>|</li>`)
	reTag  = regexp.MustCompile(`<[^>]+>`)
	reBl   = regexp.MustCompile(`\n\s*\n+`)
)

func (f *file) storyboard() ([]string, error) {
	b := f.chunk("#SBD")
	if b == nil {
		return nil, nil
	}
	_, i, ok := vlq(b, 0)
	if !ok {
		return nil, errors.New("bad #SBD")
	}
	x := pstr(b[i:])
	if k := strings.LastIndex(x, "</storyboard>"); k >= 0 {
		x = x[:k+len("</storyboard>")]
	}
	var sb struct {
		Notes []struct {
			Text string `xml:",chardata"`
		} `xml:"notes>note"`
	}
	if err := xml.Unmarshal([]byte(x), &sb); err != nil {
		return nil, fmt.Errorf("storyboard XML: %w", err)
	}
	var out []string
	for _, n := range sb.Notes {
		t := reHead.ReplaceAllString(n.Text, "")
		t = reBr.ReplaceAllString(t, "\n")
		t = html.UnescapeString(reTag.ReplaceAllString(t, ""))
		t = strings.TrimSpace(reBl.ReplaceAllString(t, "\n"))
		if t != "" {
			out = append(out, t)
		}
	}
	return out, nil
}

// ---------- rendering ----------

// rePlaceholder matches the text Papyrus puts into a new, empty scene
// (">>> Szeneninhalt <<<").
var rePlaceholder = regexp.MustCompile("^>>>[^`]*<<<$")

func headingLevel(name string, p para) int {
	switch {
	case strings.Contains(name, "Inhaltsverz") || strings.HasPrefix(name, "Index") || strings.HasPrefix(name, "INDEX"):
		return 0
	case name == "Buchtitel":
		return 1
	case strings.HasPrefix(name, "Kapitel"), name == "Abschnitt", name == "Überschrift", name == "Überschrift 1":
		return 2
	case strings.HasPrefix(name, "Überschrift "):
		if n, err := strconv.Atoi(strings.TrimPrefix(name, "Überschrift ")); err == nil {
			return min(n+1, 6)
		}
	}
	if p.Chapter {
		return 2
	}
	return 0
}

var (
	reOrdered     = regexp.MustCompile(`^\d+[.)]$`)
	reLeadAnchors = regexp.MustCompile(`^(<a id="[^"]*"></a>)+`)
	reBlockStart  = regexp.MustCompile(`^(\d+)([.)])(\s|$)|^([#>+*-])(\s|$)`)
)

// escapeBlockStart escapes text at the start of a paragraph that Markdown
// would read as a list, heading or quote ("1. Auflage" -> "1\. Auflage").
func escapeBlockStart(s string) string {
	m := reBlockStart.FindStringSubmatchIndex(s)
	switch {
	case m == nil:
		return s
	case m[2] >= 0: // "1." / "1)"
		return s[:m[3]] + `\` + s[m[3]:]
	default: // "#", ">", "-", …
		return `\` + s
	}
}

// listMarker returns the Markdown list marker for a paragraph's numbering,
// or "" if it is not a list item.
func listMarker(number string) string {
	n := strings.TrimSpace(number)
	switch {
	case n == "":
		return ""
	case utf8.RuneCountInString(n) == 1 && strings.ContainsAny(n, "•◦▪▫‣·○●■□–-*✓➢►"):
		return "- "
	case reOrdered.MatchString(n):
		return n + " "
	}
	return ""
}

type opts struct {
	md, synopsis, comments, times, ghost bool
}

func render(d *doc, styles map[int]string, o opts) string {
	var out strings.Builder
	num := map[uint32]int{}
	blank := true
	emit := func(s string) {
		if s == "" {
			if !blank {
				out.WriteString("\n")
			}
			blank = true
			return
		}
		out.WriteString(s + "\n")
		blank = false
	}
	mark := func(a anchor) string {
		if a.Bookmark != "" {
			if o.md {
				return `<a id="` + anchorID(a.Bookmark) + `"></a>`
			}
			return ""
		}
		if path, ok := d.Pictures[a.ID]; ok {
			if o.md {
				return mdImage(path)
			}
			return "[Bild: " + path + "] "
		}
		c, ok := d.Comments[a.ID]
		if !ok || !o.comments {
			return ""
		}
		if !o.md {
			return " [Kommentar: " + strings.Join(c, " / ") + "]"
		}
		// numbered anchor links rather than footnote syntax ([^1]), which
		// plain CommonMark previews (VS Code) don't link
		n, seen := num[a.ID]
		if !seen {
			n = len(num) + 1
			num[a.ID] = n
		}
		link := fmt.Sprintf(`<sup>[%d](#kommentar-%d)</sup>`, n, n)
		if !seen { // the back link from the list goes to the first reference
			link = fmt.Sprintf(`<a id="kommentar-%d-ref"></a>`, n) + link
		}
		return link
	}
	textOpts := inlineOpts{format: o.md, links: o.md, ghost: o.ghost}
	paraText := func(p para, io inlineOpts) string {
		t := inline(p, io, mark)
		if tt := strings.TrimSpace(p.Text); o.md && io.format && rePlaceholder.MatchString(tt) {
			t = "`" + tt + "`" // empty-scene placeholder, kept out of Markdown parsing
		}
		return t
	}
	// table renders consecutive row paragraphs.
	table := func(rows []para) []string {
		cols := 0
		for _, r := range rows {
			cols = max(cols, len(r.Row))
		}
		var lines []string
		for k, r := range rows {
			cells := make([]string, cols)
			for c, id := range r.Row {
				var parts []string
				for _, cp := range d.Cells[id] {
					if t := strings.TrimSpace(cp.Number + paraText(cp, textOpts)); t != "" {
						parts = append(parts, t)
					}
				}
				if o.md {
					cells[c] = strings.ReplaceAll(strings.Join(parts, "<br>"), "|", `\|`)
				} else {
					cells[c] = strings.Join(parts, " / ")
				}
			}
			if !o.md {
				lines = append(lines, strings.Join(cells, "\t"))
				continue
			}
			lines = append(lines, "| "+strings.Join(cells, " | ")+" |")
			if k == 0 { // Markdown needs a header row; the first row is it
				lines = append(lines, "|"+strings.Repeat(" --- |", cols))
			}
		}
		return lines
	}
	rowsFrom := func(i int) []para {
		j := i
		for j < len(d.Body) && d.Body[j].Row != nil {
			j++
		}
		return d.Body[i:j]
	}

	if !o.md {
		// plain: one paragraph per line, runs of empty paragraphs collapsed
		prevEmpty := true
		for i := 0; i < len(d.Body); i++ {
			p := d.Body[i]
			if p.Row != nil {
				rows := rowsFrom(i)
				for _, l := range table(rows) {
					out.WriteString(l + "\n")
				}
				i += len(rows) - 1
				prevEmpty = false
				continue
			}
			t := p.Number + paraText(p, textOpts)
			empty := strings.TrimSpace(t) == ""
			showScene := p.Scene != nil && o.synopsis
			if empty && prevEmpty && !showScene {
				continue
			}
			prevEmpty = empty
			if showScene {
				fmt.Fprintf(&out, "[Szene: %s]\n", p.Scene.Title)
			}
			if o.times && !p.Modified.IsZero() {
				t = "[" + p.Modified.Format(time.RFC3339) + "] " + t
			}
			out.WriteString(t + "\n")
		}
		return out.String()
	}

	inList := false
	endList := func() {
		if inList {
			emit("")
			inList = false
		}
	}
	for i := 0; i < len(d.Body); i++ {
		p := d.Body[i]
		if p.Scene != nil {
			endList()
			emit("")
			emit("### " + p.Scene.Title)
			if o.synopsis && p.Scene.Synopsis != "" {
				emit("")
				for _, l := range strings.Split(p.Scene.Synopsis, "\n") {
					emit("> " + strings.TrimRight(l, " "))
				}
			}
			emit("")
		}
		if p.Row != nil {
			endList()
			rows := rowsFrom(i)
			emit("")
			for _, l := range table(rows) {
				emit(l)
			}
			emit("")
			i += len(rows) - 1
			continue
		}
		lvl := headingLevel(styles[p.Style], p)
		if o.ghost && lvl == 0 && allGhost(p) {
			// ghost paragraphs in a row (empty ones between them included)
			// become one fenced block of type "ghost"
			var lines []string
			j := i
			for k := i; k < len(d.Body) && d.Body[k].Row == nil && d.Body[k].Scene == nil; k++ {
				q := d.Body[k]
				if strings.TrimSpace(q.Text) == "" {
					continue
				}
				if !allGhost(q) || headingLevel(styles[q.Style], q) > 0 {
					break
				}
				for ; j < k; j++ {
					lines = append(lines, "")
				}
				lines = append(lines, strings.TrimSpace(q.Number+inline(q, inlineOpts{ghost: true}, noMark)))
				j = k + 1
			}
			endList()
			fence := "```"
			for strings.Contains(strings.Join(lines, " "), fence) {
				fence += "`"
			}
			emit("")
			emit(fence + "ghost")
			for _, l := range lines {
				emit(l)
			}
			emit(fence)
			emit("")
			i = j - 1
			continue
		}
		text := paraText(p, inlineOpts{format: lvl == 0, links: true, ghost: o.ghost})
		if strings.TrimSpace(p.Number+text) == "" {
			endList()
			emit("")
			continue
		}
		if o.times && !p.Modified.IsZero() {
			text += fmt.Sprintf(" <!-- %s -->", p.Modified.Format(time.RFC3339))
		}
		if lvl > 0 {
			inList = false
			// bookmarks at the start go before the numbering
			lead := reLeadAnchors.FindString(text)
			emit("")
			emit(strings.Repeat("#", lvl) + " " + strings.TrimSpace(lead+p.Number+text[len(lead):]))
			emit("")
			continue
		}
		if m := listMarker(p.Number); m != "" {
			emit(m + strings.TrimSpace(text))
			inList = true
			continue
		}
		endList()
		// text that would start a list, heading or quote ("1. Auflage")
		emit(escapeBlockStart(p.Number + text))
		emit("")
	}
	if o.comments && len(num) > 0 {
		inv := make([]uint32, len(num))
		for id, n := range num {
			inv[n-1] = id
		}
		emit("")
		emit("---")
		emit("")
		for n, id := range inv {
			emit(fmt.Sprintf(`%d. <a id="kommentar-%d"></a>%s [↩](#kommentar-%d-ref)`,
				n+1, n+1, strings.Join(d.Comments[id], " "), n+1))
		}
	}
	return strings.TrimSpace(out.String()) + "\n"
}

// Markdown markers per format bit, outermost first. Kept ghost text inside
// a paragraph becomes inline code, without other markers (they would show
// literally there); whole ghost paragraphs become a "ghost" code block.
var fmtMarkers = []struct {
	bit         uint64
	open, close string
}{
	{fmtBold, "**", "**"},
	{fmtItalic, "*", "*"},
	{fmtUnderline, "<u>", "</u>"},
	{fmtMark, "==", "=="},
	{fmtGhost, "`", "`"},
}

// allGhost reports whether all visible text of a paragraph is ghost text.
func allGhost(p para) bool {
	if len(p.Fmt) == 0 || strings.TrimSpace(p.Text[:min(p.Fmt[0].Pos, len(p.Text))]) != "" {
		return false
	}
	for _, r := range p.Fmt {
		if r.Bits&fmtGhost == 0 {
			return false
		}
	}
	return true
}

func noMark(anchor) string { return "" }

type inlineOpts struct {
	format bool // Markdown format markers
	links  bool // Markdown links for references
	ghost  bool // keep ghost text
}

// inline renders a paragraph's text with its anchors (mark returns the text
// for one, "" to drop it), and as io asks for, Markdown format markers and
// links. Ghost text is left out unless io.ghost is set.
func inline(p para, io inlineOpts, mark func(anchor) string) string {
	text := p.Text
	var out []byte
	var open []int // indexes into fmtMarkers, outermost first
	markers := func(b uint64) uint64 {
		switch {
		case !io.ghost:
			return b &^ fmtGhost // dropped text needs no markers
		case b&fmtGhost != 0:
			return fmtGhost
		}
		return b
	}
	closeTo := func(to uint64) {
		k := len(open) // close from the first marker that has to go
		for i, m := range open {
			if to&fmtMarkers[m].bit == 0 {
				k = i
				break
			}
		}
		if k < len(open) {
			// keep closing markers next to the text, before trailing spaces
			trimmed := bytes.TrimRight(out, " ")
			spaces := string(out[len(trimmed):])
			out = trimmed
			for i := len(open) - 1; i >= k; i-- {
				out = append(out, fmtMarkers[open[i]].close...)
			}
			out = append(out, spaces...)
			open = open[:k]
		}
	}
	openTo := func(to uint64) {
		for m, fm := range fmtMarkers {
			if to&fm.bit != 0 && !slices.Contains(open, m) {
				open = append(open, m)
				out = append(out, fm.open...)
			}
		}
	}

	// Events at the same position: link end, closing format markers,
	// anchors, opening format markers, link start; so "**[x](#t)**" nests
	// correctly and anchors stay outside markers.
	type event struct {
		pos, order int
		do         func()
	}
	var cur uint64
	var evs []event
	for _, l := range p.Links {
		if io.links {
			evs = append(evs, event{l.End, 0, func() { out = append(out, "](#"+anchorID(l.Target)+")"...) }})
			evs = append(evs, event{l.Start, 4, func() { out = append(out, '[') }})
		}
	}
	for _, r := range p.Fmt {
		evs = append(evs, event{r.Pos, 1, func() {
			cur = r.Bits
			if io.format {
				closeTo(markers(r.Bits))
			}
		}})
		if io.format {
			evs = append(evs, event{r.Pos, 3, func() { openTo(markers(r.Bits)) }})
		}
	}
	for _, a := range p.Anchors {
		evs = append(evs, event{a.Pos, 2, func() { out = append(out, mark(a)...) }})
	}
	slices.SortStableFunc(evs, func(a, b event) int {
		if a.pos != b.pos {
			return a.pos - b.pos
		}
		return a.order - b.order
	})

	last := 0
	copyTo := func(pos int) {
		if pos = min(pos, len(text)); pos > last {
			if cur&fmtGhost == 0 || io.ghost {
				out = append(out, text[last:pos]...)
			}
			last = pos
		}
	}
	for _, e := range evs {
		copyTo(e.pos)
		e.do()
	}
	copyTo(len(text))
	closeTo(0)
	return string(out)
}

// anchorID turns a bookmark name into an HTML id usable as a link target.
func anchorID(name string) string {
	return strings.Join(strings.Fields(name), "_")
}

// mdImage renders a picture as a Markdown image.
func mdImage(path string) string {
	path = strings.ReplaceAll(path, `\`, "/")
	if strings.ContainsAny(path, " ()") {
		path = "<" + path + ">"
	}
	return "![](" + path + ")"
}

func outline(d *doc) string {
	var out strings.Builder
	for _, p := range d.Body {
		if p.Chapter {
			fmt.Fprintf(&out, "%s%s\n", p.Number, strings.TrimSpace(p.Text))
		}
		if p.Scene != nil {
			fmt.Fprintf(&out, "  - %s\n", p.Scene.Title)
			for _, l := range strings.Split(p.Scene.Synopsis, "\n") {
				if l = strings.TrimSpace(l); l != "" {
					fmt.Fprintf(&out, "      %s\n", l)
				}
			}
		}
	}
	return out.String()
}

// ---------- CLI ----------

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "paptool:", err)
	os.Exit(1)
}

const usageText = `usage: paptool <command> [options] file.pap

commands:
  md        Markdown: headings, scene titles, comments as numbered notes
  text      plain text, one paragraph per line
  outline   chapters and scenes with their synopses
  comments  all comments
  notes     sticky notes from the storyboard
  styles    paragraph style table (ID -> name)
  chunks    list chunks with offsets and sizes
  verify    check the #XOR checksum (exit 1 on mismatch)
  help      show this help

options (md, text):
  --synopsis     include scene synopses (md) / scene markers (text)
  --nocomments   leave comments out
  --times        show each paragraph's last-modified time
  --ghost        keep ghost text, in Markdown as a "ghost" code block
                 (left out by default, as in Papyrus' export)
`

func usage() {
	fmt.Fprint(os.Stderr, usageText)
	os.Exit(2)
}

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	cmd := os.Args[1]
	switch cmd {
	case "help", "-h", "--help":
		fmt.Print(usageText)
		return
	}
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	synopsis := fs.Bool("synopsis", false, "")
	nocomments := fs.Bool("nocomments", false, "")
	times := fs.Bool("times", false, "")
	ghost := fs.Bool("ghost", false, "")
	// Options may come before or after the file name; "--" ends them. All
	// options are booleans, so none takes a separate value.
	var optArgs, files []string
	args := os.Args[2:]
	for i, a := range args {
		if a == "--" {
			files = append(files, args[i+1:]...)
			break
		}
		if strings.HasPrefix(a, "-") && a != "-" {
			optArgs = append(optArgs, a)
		} else {
			files = append(files, a)
		}
	}
	if err := fs.Parse(optArgs); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Print(usageText)
			return
		}
		fmt.Fprintf(os.Stderr, "paptool: %s\n\n", strings.Replace(err.Error(), " -", " --", 1))
		usage()
	}
	if len(files) != 1 {
		usage()
	}
	f, err := open(files[0])
	if err != nil {
		fatal(err)
	}

	switch cmd {
	case "chunks":
		for _, c := range f.chunks {
			fmt.Printf("%#07x  %-4s  %7d\n", c.Offset, c.Tag, len(c.Data))
		}
		return
	case "verify":
		st, co, ok := f.checksum()
		if !ok {
			fatal(errors.New("no #XOR chunk"))
		}
		if st != co {
			fmt.Printf("BAD  stored %#08x, computed %#08x\n", st, co)
			os.Exit(1)
		}
		fmt.Printf("OK   %#08x\n", st)
		return
	case "styles":
		m := f.styles()
		for id := 0; id < 1024; id++ {
			if n, ok := m[id]; ok {
				fmt.Printf("%4d  %s\n", id, n)
			}
		}
		return
	case "notes":
		notes, err := f.storyboard()
		if err != nil {
			fatal(err)
		}
		for _, n := range notes {
			fmt.Println("- " + strings.ReplaceAll(n, "\n", "\n  "))
		}
		return
	}

	d, err := f.document()
	if err != nil {
		fatal(err)
	}
	switch cmd {
	case "md", "text":
		fmt.Print(render(d, f.styles(), opts{md: cmd == "md", synopsis: *synopsis, comments: !*nocomments, times: *times, ghost: *ghost}))
	case "outline":
		fmt.Print(outline(d))
	case "comments":
		for _, id := range d.order {
			fmt.Println("- " + strings.Join(d.Comments[id], "\n  "))
		}
	default:
		usage()
	}
	for w := range d.warnings {
		fmt.Fprintln(os.Stderr, "paptool: warning:", w)
	}
}
