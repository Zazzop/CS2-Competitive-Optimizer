// Package vdf parses and writes Valve KeyValues text files (libraryfolders.vdf,
// appmanifest_*.acf, localconfig.vdf, loginusers.vdf, cs2_video.txt).
// Key order is preserved so files can be rewritten with minimal diffs, and
// lookups are case-insensitive like Valve's own implementation.
package vdf

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode"
)

// Node is either a string value (Children == nil, IsObject false) or an object.
type Node struct {
	Key      string
	Value    string
	Children []*Node
	IsObject bool
}

// Get returns the first child matching key (case-insensitive).
func (n *Node) Get(key string) *Node {
	if n == nil {
		return nil
	}
	for _, c := range n.Children {
		if strings.EqualFold(c.Key, key) {
			return c
		}
	}
	return nil
}

// Path follows a chain of keys.
func (n *Node) Path(keys ...string) *Node {
	cur := n
	for _, k := range keys {
		cur = cur.Get(k)
		if cur == nil {
			return nil
		}
	}
	return cur
}

// String returns the value at keys, or "" if absent.
func (n *Node) String(keys ...string) string {
	if v := n.Path(keys...); v != nil && !v.IsObject {
		return v.Value
	}
	return ""
}

// Set sets (or appends) a string value on an object node.
func (n *Node) Set(key, value string) *Node {
	if c := n.Get(key); c != nil && !c.IsObject {
		c.Value = value
		return c
	}
	c := &Node{Key: key, Value: value}
	n.Children = append(n.Children, c)
	return c
}

// Delete removes all children matching key.
func (n *Node) Delete(key string) {
	out := n.Children[:0]
	for _, c := range n.Children {
		if !strings.EqualFold(c.Key, key) {
			out = append(out, c)
		}
	}
	n.Children = out
}

// Ensure returns the object child at key, creating it if missing.
func (n *Node) Ensure(key string) *Node {
	if c := n.Get(key); c != nil && c.IsObject {
		return c
	}
	c := &Node{Key: key, IsObject: true}
	n.Children = append(n.Children, c)
	return c
}

// Objects returns the object children.
func (n *Node) Objects() []*Node {
	var out []*Node
	for _, c := range n.Children {
		if c.IsObject {
			out = append(out, c)
		}
	}
	return out
}

// ErrSyntax is returned for malformed input.
var ErrSyntax = errors.New("vdf syntax error")

type lexer struct {
	r    *bufio.Reader
	line int
}

type tokKind int

const (
	tEOF tokKind = iota
	tString
	tOpen
	tClose
)

func (l *lexer) next() (tokKind, string, error) {
	for {
		r, _, err := l.r.ReadRune()
		if err == io.EOF {
			return tEOF, "", nil
		}
		if err != nil {
			return tEOF, "", err
		}
		switch {
		case r == '\n':
			l.line++
		case unicode.IsSpace(r) || r == 0xFEFF:
		case r == '/':
			n, _, _ := l.r.ReadRune()
			if n != '/' {
				return tEOF, "", fmt.Errorf("%w: line %d: stray '/'", ErrSyntax, l.line+1)
			}
			if _, err := l.r.ReadString('\n'); err != nil && err != io.EOF {
				return tEOF, "", err
			}
			l.line++
		case r == '{':
			return tOpen, "", nil
		case r == '}':
			return tClose, "", nil
		case r == '"':
			var b strings.Builder
			for {
				c, _, err := l.r.ReadRune()
				if err != nil {
					return tEOF, "", fmt.Errorf("%w: line %d: unterminated string", ErrSyntax, l.line+1)
				}
				if c == '\\' {
					e, _, err := l.r.ReadRune()
					if err != nil {
						return tEOF, "", fmt.Errorf("%w: unterminated escape", ErrSyntax)
					}
					switch e {
					case 'n':
						b.WriteRune('\n')
					case 't':
						b.WriteRune('\t')
					case '\\', '"':
						b.WriteRune(e)
					default: // Valve leaves unknown escapes literally
						b.WriteRune('\\')
						b.WriteRune(e)
					}
					continue
				}
				if c == '"' {
					return tString, b.String(), nil
				}
				if c == '\n' {
					l.line++
				}
				b.WriteRune(c)
			}
		case r == '[': // conditional like [$WIN32] — skip
			if _, err := l.r.ReadString(']'); err != nil {
				return tEOF, "", fmt.Errorf("%w: unterminated conditional", ErrSyntax)
			}
		default: // unquoted token
			var b strings.Builder
			b.WriteRune(r)
			for {
				c, _, err := l.r.ReadRune()
				if err != nil {
					break
				}
				if unicode.IsSpace(c) || c == '{' || c == '}' || c == '"' {
					_ = l.r.UnreadRune()
					break
				}
				b.WriteRune(c)
			}
			return tString, b.String(), nil
		}
	}
}

// Parse reads a KeyValues document. The returned root is a synthetic object
// whose children are the top-level keys.
func Parse(r io.Reader) (*Node, error) {
	l := &lexer{r: bufio.NewReader(r)}
	root := &Node{IsObject: true}
	if err := parseBody(l, root, true); err != nil {
		return nil, err
	}
	return root, nil
}

// ParseString is a convenience wrapper.
func ParseString(s string) (*Node, error) { return Parse(strings.NewReader(s)) }

func parseBody(l *lexer, parent *Node, top bool) error {
	for {
		k, key, err := l.next()
		if err != nil {
			return err
		}
		switch k {
		case tEOF:
			if top {
				return nil
			}
			return fmt.Errorf("%w: unexpected end of file (missing '}')", ErrSyntax)
		case tClose:
			if top {
				return fmt.Errorf("%w: line %d: unexpected '}'", ErrSyntax, l.line+1)
			}
			return nil
		case tOpen:
			return fmt.Errorf("%w: line %d: '{' without key", ErrSyntax, l.line+1)
		}
		vk, val, err := l.next()
		if err != nil {
			return err
		}
		switch vk {
		case tString:
			parent.Children = append(parent.Children, &Node{Key: key, Value: val})
		case tOpen:
			child := &Node{Key: key, IsObject: true}
			parent.Children = append(parent.Children, child)
			if err := parseBody(l, child, false); err != nil {
				return err
			}
		default:
			return fmt.Errorf("%w: line %d: key %q has no value", ErrSyntax, l.line+1, key)
		}
	}
}

// Marshal writes the document using Valve's tab-indented style.
func Marshal(root *Node) string {
	var b strings.Builder
	for _, c := range root.Children {
		write(&b, c, 0)
	}
	return b.String()
}

func quote(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return `"` + s + `"`
}

func write(b *strings.Builder, n *Node, depth int) {
	ind := strings.Repeat("\t", depth)
	if n.IsObject {
		fmt.Fprintf(b, "%s%s\n%s{\n", ind, quote(n.Key), ind)
		for _, c := range n.Children {
			write(b, c, depth+1)
		}
		fmt.Fprintf(b, "%s}\n", ind)
		return
	}
	fmt.Fprintf(b, "%s%s\t\t%s\n", ind, quote(n.Key), quote(n.Value))
}
