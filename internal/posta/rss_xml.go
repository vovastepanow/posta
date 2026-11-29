package posta

import (
	"bytes"
	"encoding/xml"
	"io"
	"regexp"
	"strings"

	"golang.org/x/net/html/charset"
)

// xnode — узел XML: имя с привычным префиксом (media:content), атрибуты, дети, текст, сырая разметка внутри.
type xnode struct {
	N   string
	A   map[string]string
	K   []*xnode
	T   string
	Raw string
}

var nsPrefix = map[string]string{
	"http://search.yahoo.com/mrss/":               "media",
	"http://purl.org/rss/1.0/modules/content/":    "content",
	"http://purl.org/dc/elements/1.1/":            "dc",
	"http://www.youtube.com/xml/schemas/2015":     "yt",
	"http://www.w3.org/1999/02/22-rdf-syntax-ns#": "rdf",
	"http://www.w3.org/2005/Atom":                 "",
	"http://purl.org/rss/1.0/":                    "",
}

func xname(n xml.Name) string {
	p, ok := nsPrefix[n.Space]
	if !ok && n.Space != "" && !strings.Contains(n.Space, "/") {
		p = n.Space // необъявленный префикс остаётся как есть
	}
	if p == "" {
		return n.Local
	}
	return p + ":" + n.Local
}

var rssEncodingDeclaration = regexp.MustCompile(`(?i)^\s*<\?xml\s+[^>]{0,200}encoding\s*=\s*["']([a-z0-9_.-]+)["']`)

// Decode declared legacy encodings before parsing; XML offsets then refer
// to the same UTF-8 bytes as the extracted markup, not the original bytes.
func rssUTF8(data []byte) ([]byte, bool) {
	data = bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})
	label := ""
	if bytes.HasPrefix(data, []byte{0xff, 0xfe}) {
		label = "utf-16le"
		data = data[2:]
	} else if bytes.HasPrefix(data, []byte{0xfe, 0xff}) {
		label = "utf-16be"
		data = data[2:]
	} else if m := rssEncodingDeclaration.FindSubmatch(data[:min(len(data), 256)]); len(m) == 2 {
		label = strings.ToLower(string(m[1]))
	}
	if label == "" || label == "utf-8" || label == "utf8" {
		return data, true
	}
	reader, err := charset.NewReaderLabel(label, bytes.NewReader(data))
	if err != nil {
		return nil, false
	}
	decoded, err := io.ReadAll(io.LimitReader(reader, 16<<20+1))
	return decoded, err == nil && len(decoded) <= 16<<20
}

// rssLoad — дерево XML или nil (не XML).
func rssLoad(data []byte) *xnode {
	if trimmed:=bytes.TrimSpace(bytes.TrimPrefix(data,[]byte{0xef,0xbb,0xbf}));len(trimmed)>0&&trimmed[0]=='{' {
		return jsonFeedTree(trimmed)
	}
	data, ok := rssUTF8(data)
	if !ok {
		return nil
	}
	// All raw markup slices share one immutable string, rather than copying
	// the same nested markup for every ancestor node.
	raw := string(data)
	d := xml.NewDecoder(strings.NewReader(raw))
	d.Strict = false
	// HTMLAutoClose здесь не нужен: он закрывал <link> сразу после открытия, и лента RSS 2.0 обрывалась на первом же <link>
	d.Entity = xml.HTMLEntity
	d.CharsetReader = func(label string, input io.Reader) (io.Reader, error) { return input, nil }
	root := &xnode{N: "#root"}
	stack := []*xnode{root}
	starts := []int64{0}
	for {
		off := d.InputOffset()
		tok, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil // A truncated or invalid document is not an empty feed.
		}
		top := stack[len(stack)-1]
		switch t := tok.(type) {
		case xml.StartElement:
			if len(stack) > 60 {
				return nil
			}
			n := &xnode{N: xname(t.Name), A: map[string]string{}}
			for _, at := range t.Attr {
				n.A[xname(at.Name)] = at.Value
				if at.Name.Space == "" {
					n.A[at.Name.Local] = at.Value
				}
			}
			top.K = append(top.K, n)
			stack = append(stack, n)
			starts = append(starts, d.InputOffset())
		case xml.EndElement:
			if len(stack) > 1 {
				s := starts[len(starts)-1]
				if off >= s && int(off) <= len(data) {
					top.Raw = raw[s:off]
				}
				stack = stack[:len(stack)-1]
				starts = starts[:len(starts)-1]
			}
		case xml.CharData:
			top.T += string(t)
		}
	}
	if len(root.K) != 1 || len(stack) != 1 {
		return nil
	}
	return root.K[0]
}

func rssIsFeed(doc *xnode) bool {
	return doc != nil && (doc.N == "rss" || doc.N == "feed" || doc.N == "rdf:RDF")
}

func (n *xnode) kids(name string) []*xnode {
	if n == nil {
		return nil
	}
	var out []*xnode
	for _, k := range n.K {
		if k.N == name {
			out = append(out, k)
		}
	}
	return out
}

func (n *xnode) kid(name string) *xnode {
	if n != nil {
		for _, k := range n.K {
			if k.N == name {
				return k
			}
		}
	}
	return nil
}

func (n *xnode) text() string {
	if n == nil {
		return ""
	}
	return n.T
}

// html — текст (в том числе из CDATA) или, у XHTML-контента Atom, вложенная разметка.
func (n *xnode) html() string {
	if n == nil {
		return ""
	}
	if len(n.K) == 0 {
		return n.T
	}
	return n.Raw
}
