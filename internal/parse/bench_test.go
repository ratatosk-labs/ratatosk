package parse

import (
	"strings"
	"testing"
)

func benchTitles(b *testing.B, dir string) []string {
	var out []string
	for file, cases := range loadFixtures(&testing.T{}) {
		if strings.HasPrefix(file, dir) {
			for _, c := range cases {
				if c.Title != "" {
					out = append(out, c.Title)
				}
			}
		}
	}
	return out
}

func BenchmarkSeries(b *testing.B) {
	ts := benchTitles(b, "sonarr/")
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		Series(ts[i%len(ts)])
	}
}

func BenchmarkMovie(b *testing.B) {
	ts := benchTitles(b, "radarr/")
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		Movie(ts[i%len(ts)])
	}
}

func BenchmarkCompileAll(b *testing.B) {
	for i := 0; i < b.N; i++ {
		for k := range upstreamRegexes {
			compile(k)
		}
	}
}
