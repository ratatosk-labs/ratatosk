package parse

import "testing"

func TestUpstreamRegexesCompile(t *testing.T) {
	for key := range upstreamRegexes {
		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Error(r)
				}
			}()
			compile(key) // table entries compile at init; this checks the keys
		}()
	}
}
