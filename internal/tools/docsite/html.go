package main

import (
	"bytes"
	"html"
)

// attrFunc is given each attribute of each tag, its value unescaped,
// and returns a new value and true to replace it.
type attrFunc func(name, value string) (string, bool, error)

// eachAttr calls f with every attribute of every start tag in b, and
// returns b with the values f replaced, each written double-quoted and
// escaped; the rest of b is kept byte for byte.
//
// It reads tags, not text: in what pandoc writes, a < in text (in code
// too) is always &lt;, so every < begins a tag of the page's HTML, raw
// HTML included. Text that looks like an attribute, such as
// <code>href="x.md"</code>, is therefore never seen. Values may be
// double-quoted, single-quoted or bare. Comments, end tags and
// declarations are kept as they are.
func eachAttr(b []byte, f attrFunc) ([]byte, error) {
	var out bytes.Buffer
	out.Grow(len(b))
	for {
		i := bytes.IndexByte(b, '<')
		if i < 0 {
			out.Write(b)
			return out.Bytes(), nil
		}
		out.Write(b[:i])
		b = b[i:]
		n, err := tag(b, &out, f)
		if err != nil {
			return nil, err
		}
		b = b[n:]
	}
}

// tag writes the tag at the start of b (which begins with <) to out,
// with f's replacements, and returns how many bytes of b it took.
func tag(b []byte, out *bytes.Buffer, f attrFunc) (int, error) {
	switch {
	case bytes.HasPrefix(b, []byte("<!--")):
		end := bytes.Index(b[4:], []byte("-->"))
		if end < 0 {
			out.Write(b)
			return len(b), nil
		}
		n := 4 + end + 3
		out.Write(b[:n])
		return n, nil
	case len(b) < 2 || !isLetter(b[1]):
		// An end tag, a declaration, or a < that begins no tag.
		end := bytes.IndexByte(b[1:], '>')
		if end < 0 || len(b) < 2 || (b[1] != '/' && b[1] != '!' && b[1] != '?') {
			out.WriteByte('<')
			return 1, nil
		}
		out.Write(b[:end+2])
		return end + 2, nil
	}
	i := 1
	for i < len(b) && !isSpace(b[i]) && b[i] != '>' && b[i] != '/' {
		i++
	}
	out.Write(b[:i])
	for {
		start := i
		for i < len(b) && isSpace(b[i]) {
			i++
		}
		if i >= len(b) {
			out.Write(b[start:])
			return len(b), nil
		}
		if b[i] == '>' || b[i] == '/' {
			end := bytes.IndexByte(b[i:], '>')
			if end < 0 {
				out.Write(b[start:])
				return len(b), nil
			}
			out.Write(b[start : i+end+1])
			return i + end + 1, nil
		}
		nameStart := i
		for i < len(b) && !isSpace(b[i]) && b[i] != '=' && b[i] != '>' && b[i] != '/' {
			i++
		}
		name := string(bytes.ToLower(b[nameStart:i]))
		j := i
		for j < len(b) && isSpace(b[j]) {
			j++
		}
		if j >= len(b) || b[j] != '=' {
			// An attribute with no value.
			out.Write(b[start:i])
			continue
		}
		j++
		for j < len(b) && isSpace(b[j]) {
			j++
		}
		var raw []byte
		switch {
		case j < len(b) && (b[j] == '"' || b[j] == '\''):
			end := bytes.IndexByte(b[j+1:], b[j])
			if end < 0 {
				out.Write(b[start:])
				return len(b), nil
			}
			raw = b[j+1 : j+1+end]
			j += end + 2
		default:
			k := j
			for k < len(b) && !isSpace(b[k]) && b[k] != '>' {
				k++
			}
			raw = b[j:k]
			j = k
		}
		v, ok, err := f(name, html.UnescapeString(string(raw)))
		if err != nil {
			return 0, err
		}
		if ok {
			out.Write(b[start:nameStart])
			out.WriteString(name + `="` + html.EscapeString(v) + `"`)
		} else {
			out.Write(b[start:j])
		}
		i = j
	}
}

func isLetter(c byte) bool { return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' }

func isSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' }
