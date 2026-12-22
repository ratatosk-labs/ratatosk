package main

import (
	"flag"
	"fmt"
	"go/format"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// upstreamRegex is one extracted `new Regex(...)` / `new RegexReplace(...)`.
type upstreamRegex struct {
	pattern string
	opts    []string // RegexOptions names
	repl    *string  // RegexReplace replacement; nil for Regex
}

var declRe = regexp.MustCompile(`static readonly (?:Regex|RegexReplace)(?:\[\])?\s+(\w+)\s*=`)

// extractRegexes returns every static Regex/RegexReplace field of a C# class,
// keyed by field name, in declaration order.
func extractRegexes(src string) (map[string][]upstreamRegex, []string, error) {
	src = stripComments(src)
	out := map[string][]upstreamRegex{}
	var order []string
	for _, loc := range declRe.FindAllStringSubmatchIndex(src, -1) {
		name := src[loc[2]:loc[3]]
		rs, err := scanInitializer(src, loc[1])
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", name, err)
		}
		// Resolve interpolated {Field} references to earlier regex fields.
		for i := range rs {
			parts := strings.Split(rs[i].pattern, "\x00")
			for j := 1; j < len(parts); j += 2 {
				ref, ok := out[parts[j]]
				if !ok || len(ref) != 1 {
					return nil, nil, fmt.Errorf("%s: cannot resolve {%s}", name, parts[j])
				}
				parts[j] = ref[0].pattern
			}
			rs[i].pattern = strings.Join(parts, "")
		}
		out[name] = rs
		order = append(order, name)
	}
	return out, order, nil
}

func stripComments(src string) string {
	var lines []string
	for _, l := range strings.Split(src, "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), "//") {
			l = ""
		}
		lines = append(lines, l)
	}
	return stripBlockComments(strings.Join(lines, "\n"))
}

var newCallRe = regexp.MustCompile(`^new\s*(?:Regex|RegexReplace)?\s*\(`)

// scanInitializer walks from i to the terminating ';' collecting constructor calls.
func scanInitializer(s string, i int) ([]upstreamRegex, error) {
	var out []upstreamRegex
	for i < len(s) {
		switch {
		case s[i] == ';':
			return out, nil
		case isStringStart(s[i:]):
			l := &lexer{s: s, i: i}
			if _, err := l.value(); err != nil {
				return nil, err
			}
			i = l.i
		case newCallRe.MatchString(s[i:]):
			l := &lexer{s: s, i: i + len(newCallRe.FindString(s[i:]))}
			r, err := l.regexArgs()
			if err != nil {
				return nil, err
			}
			out = append(out, r)
			i = l.i
		default:
			i++
		}
	}
	return nil, fmt.Errorf("no terminating ';'")
}

var (
	optRe      = regexp.MustCompile(`^RegexOptions\.(\w+)`)
	fieldRefRe = regexp.MustCompile(`^[A-Z]\w*\b`)
)

// regexArgs parses (pattern [, replacement], options...) up to ')'.
func (l *lexer) regexArgs() (upstreamRegex, error) {
	var r upstreamRegex
	var strs []string
	for {
		c := l.peek()
		switch {
		case c == ')':
			l.i++
			if len(strs) == 0 {
				return r, fmt.Errorf("regex without pattern")
			}
			r.pattern = strs[0]
			if len(strs) > 1 {
				r.repl = &strs[1]
			}
			return r, nil
		case c == ',' || c == '|' || c == '+':
			l.i++
		case c == '"' || isStringStart(l.s[l.i:]):
			v, err := l.value()
			if err != nil {
				return r, err
			}
			// "a" + "b" continues the previous argument.
			if len(strs) > 0 && l.concat {
				strs[len(strs)-1] += v.(string)
			} else {
				strs = append(strs, v.(string))
			}
			l.concat = l.peek() == '+'
		case fieldRefRe.MatchString(l.s[l.i:]) && !optRe.MatchString(l.s[l.i:]) && !strings.HasPrefix(l.s[l.i:], "string."):
			// A Regex field concatenated into the pattern: resolved later.
			name := fieldRefRe.FindString(l.s[l.i:])
			l.i += len(name)
			ph := "\x00" + name + "\x00"
			if len(strs) > 0 && l.concat {
				strs[len(strs)-1] += ph
			} else {
				strs = append(strs, ph)
			}
			l.concat = l.peek() == '+'
		case strings.HasPrefix(l.s[l.i:], "string.Empty"):
			l.i += len("string.Empty")
			strs = append(strs, "")
		case optRe.MatchString(l.s[l.i:]):
			m := optRe.FindStringSubmatch(l.s[l.i:])
			l.i += len(m[0])
			r.opts = append(r.opts, m[1])
		default:
			return r, fmt.Errorf("unsupported argument at %q", l.s[l.i:min(l.i+40, len(l.s))])
		}
	}
}

var goOpts = map[string]string{
	"IgnoreCase":              "regexp2.IgnoreCase",
	"IgnorePatternWhitespace": "regexp2.IgnorePatternWhitespace",
	"Multiline":               "regexp2.Multiline",
	"Singleline":              "regexp2.Singleline",
	"ExplicitCapture":         "regexp2.ExplicitCapture",
	"RightToLeft":             "regexp2.RightToLeft",
	"Compiled":                "",
	"CultureInvariant":        "",
}

func goString(s string) string {
	if !strings.Contains(s, "`") {
		return "`" + s + "`"
	}
	return strconv.Quote(s)
}

func portRegex(args []string) {
	fs := flag.NewFlagSet("regex", flag.ExitOnError)
	src := fs.String("src", "", "directory with sonarr/ and radarr/ parser sources (<Class>.cs)")
	out := fs.String("out", "internal/parse/upstream_gen.go", "output Go file")
	sonarrSHA := fs.String("sonarr-sha", "", "Sonarr commit")
	radarrSHA := fs.String("radarr-sha", "", "Radarr commit")
	fs.Parse(args)

	var b strings.Builder
	fmt.Fprintf(&b, "// Code generated by `just port-regex` from Sonarr %s and Radarr %s; DO NOT EDIT.\n\n", *sonarrSHA, *radarrSHA)
	b.WriteString("package parse\n\nimport \"github.com/dlclark/regexp2/v2\"\n\n")
	b.WriteString("// upstreamRegexes holds every static Regex/RegexReplace field of the upstream\n")
	b.WriteString("// parser classes, keyed \"<app>/<Class>.<Field>\", in declaration order.\n")
	b.WriteString("var upstreamRegexes = map[string][]upstreamRegex{\n")
	for _, app := range []string{"sonarr", "radarr"} {
		files, _ := filepath.Glob(filepath.Join(*src, app, "*.cs"))
		sort.Strings(files)
		for _, f := range files {
			class := strings.TrimSuffix(filepath.Base(f), ".cs")
			data, err := os.ReadFile(f)
			if err != nil {
				log.Fatal(err)
			}
			fields, order, err := extractRegexes(string(data))
			if err != nil {
				log.Fatalf("%s: %v", f, err)
			}
			for _, name := range order {
				fmt.Fprintf(&b, "%q: {\n", app+"/"+class+"."+name)
				for _, r := range fields[name] {
					var opts []string
					for _, o := range r.opts {
						g, ok := goOpts[o]
						if !ok {
							log.Fatalf("%s.%s: unsupported option %s", class, name, o)
						}
						if g != "" {
							opts = append(opts, g)
						}
					}
					opt := ""
					if len(opts) > 0 {
						opt = ", " + strings.Join(opts, "|")
					}
					repl := "nil"
					if r.repl != nil {
						repl = "ptr(" + strconv.Quote(*r.repl) + ")"
					}
					fmt.Fprintf(&b, "{regexp2.MustCompile(%s%s), %s},\n", goString(r.pattern), opt, repl)
				}
				b.WriteString("},\n")
			}
		}
	}
	b.WriteString("}\n")
	code, err := format.Source([]byte(b.String()))
	if err != nil {
		log.Fatalf("gofmt: %v", err)
	}
	if err := os.WriteFile(*out, code, 0o644); err != nil {
		log.Fatal(err)
	}
}

func isStringStart(s string) bool {
	for _, p := range []string{`"`, `@"`, `@$"`, `$@"`} {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}
