// Command arrport ports parts of Sonarr and Radarr into ratatosk:
//
//	arrport fixtures ...  parser test cases -> testdata/parse (see fixtures.go)
//	arrport regex ...     parser regexes    -> internal/parse/upstream_gen.go (see regex.go)
//
// Both read upstream C# sources at pinned commits; see `just port-fixtures`
// and `just port-regex`.
package main

import (
	"fmt"
	"os"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: arrport fixtures|regex [flags]")
		os.Exit(2)
	}
	switch os.Args[1] {
	case "fixtures":
		portFixtures(os.Args[2:])
	case "regex":
		portRegex(os.Args[2:])
	default:
		fmt.Fprintln(os.Stderr, "usage: arrport fixtures|regex [flags]")
		os.Exit(2)
	}
}
