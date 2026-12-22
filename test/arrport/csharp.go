package main

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// enumRef is a C# member access such as Quality.WEBDL1080p.
type enumRef struct{ Type, Name string }

type method struct {
	Name   string
	Params []string
	Body   string
	Cases  [][]any // positional args per [TestCase]
}

var (
	sigRe     = regexp.MustCompile(`(?m)^\s*public void (\w+)\(([^)]*)\)`)
	caseStart = regexp.MustCompile(`(?m)^\s*\[TestCase\(`)
)

// parseFixture extracts every parameterised test method and its cases.
// Commented-out attributes and cases with Ignore/Explicit are dropped.
func parseFixture(src string) ([]method, error) {
	var lines []string
	for _, l := range strings.Split(src, "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), "//") {
			l = ""
		}
		lines = append(lines, l)
	}
	src = strings.Join(lines, "\n")
	src = stripBlockComments(src)

	var out []method
	var pending [][]any
	pos := 0
	for {
		sig := sigRe.FindStringSubmatchIndex(src[pos:])
		cs := caseStart.FindStringIndex(src[pos:])
		if sig == nil {
			return out, nil
		}
		if cs != nil && cs[0] < sig[0] {
			l := &lexer{s: src, i: pos + cs[1]}
			args, skip, err := l.args()
			if err != nil {
				return nil, fmt.Errorf("offset %d: %w", pos+cs[0], err)
			}
			if !skip {
				pending = append(pending, args)
			}
			pos = l.i
			continue
		}
		name := src[pos+sig[2] : pos+sig[3]]
		params := paramNames(src[pos+sig[4] : pos+sig[5]])
		bodyStart := pos + sig[1]
		end := strings.Index(src[bodyStart:], "\n        }\n")
		if end < 0 {
			end = len(src) - bodyStart
		}
		out = append(out, method{Name: name, Params: params, Body: src[bodyStart : bodyStart+end], Cases: pending})
		pending = nil
		pos = bodyStart
	}
}

func stripBlockComments(s string) string {
	for {
		i := strings.Index(s, "/*")
		if i < 0 {
			return s
		}
		j := strings.Index(s[i:], "*/")
		if j < 0 {
			return s[:i]
		}
		s = s[:i] + s[i+j+2:]
	}
}

func paramNames(s string) []string {
	var names []string
	for _, p := range strings.Split(s, ",") {
		p, _, _ = strings.Cut(p, "=")
		f := strings.Fields(p)
		if len(f) > 0 {
			names = append(names, f[len(f)-1])
		}
	}
	return names
}

type lexer struct {
	s      string
	i      int
	concat bool // last string literal was followed by '+'
}

func (l *lexer) ws() {
	for l.i < len(l.s) && strings.ContainsRune(" \t\r\n", rune(l.s[l.i])) {
		l.i++
	}
}

func (l *lexer) peek() byte {
	l.ws()
	if l.i >= len(l.s) {
		return 0
	}
	return l.s[l.i]
}

// args parses "a, b, Name = c)" up to and including the closing paren.
// skip reports an Ignore/Explicit named argument.
func (l *lexer) args() (args []any, skip bool, err error) {
	for {
		if l.peek() == ')' {
			l.i++
			return args, skip, nil
		}
		if m := regexp.MustCompile(`^(\w+)\s*=[^=]`).FindStringSubmatch(l.s[l.i:]); m != nil {
			l.i += len(m[1])
			l.ws()
			l.i++ // '='
			if _, err := l.value(); err != nil {
				return nil, false, err
			}
			if m[1] == "Ignore" || m[1] == "IgnoreReason" || m[1] == "Explicit" {
				skip = true
			}
		} else {
			v, err := l.value()
			if err != nil {
				return nil, false, err
			}
			args = append(args, v)
		}
		switch l.peek() {
		case ',':
			l.i++
		case ')':
		default:
			return nil, false, fmt.Errorf("unexpected %q", l.s[l.i:min(l.i+20, len(l.s))])
		}
	}
}

var (
	numRe      = regexp.MustCompile(`^-?\d+(\.\d+)?[mMdDfFlL]?`)
	identRe    = regexp.MustCompile(`^[A-Za-z_][\w.]*`)
	castRe     = regexp.MustCompile(`^\((int|decimal|double|long)\)`)
	newRe      = regexp.MustCompile(`^new\s*(\w+\s*)?\[\s*\]\s*\{`)
	emptyArrRe = regexp.MustCompile(`^new\s+\w+\[0\]`)
)

func (l *lexer) value() (any, error) {
	l.ws()
	rest := l.s[l.i:]
	switch {
	case strings.HasPrefix(rest, `@$"`) || strings.HasPrefix(rest, `$@"`):
		// Interpolated verbatim string: {{ }} are literal braces, {Name}
		// becomes "\x00Name\x00" for the caller to resolve.
		l.i += 2
		s, err := l.verbatim()
		if err != nil {
			return nil, err
		}
		var b strings.Builder
		for i := 0; i < len(s); i++ {
			switch {
			case strings.HasPrefix(s[i:], "{{"), strings.HasPrefix(s[i:], "}}"):
				b.WriteByte(s[i])
				i++
			case s[i] == '{':
				j := strings.IndexByte(s[i:], '}')
				b.WriteString("\x00" + s[i+1:i+j] + "\x00")
				i += j
			default:
				b.WriteByte(s[i])
			}
		}
		return b.String(), nil
	case strings.HasPrefix(rest, `@"`):
		l.i++
		return l.verbatim()
	case strings.HasPrefix(rest, `"`):
		return l.str()
	case castRe.MatchString(rest):
		l.i += len(castRe.FindString(rest))
		return l.value()
	case emptyArrRe.MatchString(rest):
		l.i += len(emptyArrRe.FindString(rest))
		return []any{}, nil
	case newRe.MatchString(rest):
		l.i += len(newRe.FindString(rest))
		var items []any
		for {
			if l.peek() == '}' {
				l.i++
				return items, nil
			}
			v, err := l.value()
			if err != nil {
				return nil, err
			}
			items = append(items, v)
			if l.peek() == ',' {
				l.i++
			}
		}
	case numRe.MatchString(rest):
		n := numRe.FindString(rest)
		l.i += len(n)
		n = strings.TrimRight(n, "mMdDfFlL")
		if strings.Contains(n, ".") {
			return strconv.ParseFloat(n, 64)
		}
		return strconv.Atoi(n)
	case identRe.MatchString(rest):
		id := identRe.FindString(rest)
		l.i += len(id)
		switch id {
		case "true":
			return true, nil
		case "false":
			return false, nil
		case "null":
			return nil, nil
		}
		t, n, ok := strings.Cut(id, ".")
		if !ok {
			return nil, fmt.Errorf("bare identifier %q", id)
		}
		return enumRef{t, n}, nil
	}
	return nil, fmt.Errorf("cannot parse value at %q", rest[:min(30, len(rest))])
}

func (l *lexer) str() (string, error) {
	l.i++ // opening quote
	var b strings.Builder
	for l.i < len(l.s) {
		c := l.s[l.i]
		switch c {
		case '"':
			l.i++
			return b.String(), nil
		case '\\':
			l.i++
			e := l.s[l.i]
			switch e {
			case 'n':
				b.WriteByte('\n')
			case 't':
				b.WriteByte('\t')
			case 'r':
				b.WriteByte('\r')
			case '0':
				b.WriteByte(0)
			case 'u':
				r, err := strconv.ParseUint(l.s[l.i+1:l.i+5], 16, 32)
				if err != nil {
					return "", err
				}
				b.WriteRune(rune(r))
				l.i += 4
			default:
				b.WriteByte(e)
			}
			l.i++
		default:
			_, size := utf8.DecodeRuneInString(l.s[l.i:])
			b.WriteString(l.s[l.i : l.i+size])
			l.i += size
		}
	}
	return "", fmt.Errorf("unterminated string")
}

// verbatim reads a C# verbatim string body starting at its opening quote.
func (l *lexer) verbatim() (string, error) {
	l.i++
	var b strings.Builder
	for l.i < len(l.s) {
		if l.s[l.i] == '"' {
			if l.i+1 < len(l.s) && l.s[l.i+1] == '"' {
				b.WriteByte('"')
				l.i += 2
				continue
			}
			l.i++
			return b.String(), nil
		}
		b.WriteByte(l.s[l.i])
		l.i++
	}
	return "", fmt.Errorf("unterminated verbatim string")
}
