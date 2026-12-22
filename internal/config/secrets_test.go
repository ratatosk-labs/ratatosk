package config

import (
	"slices"
	"testing"
)

// With a yggdrasil server, its keys are used: TMDB's and TheTVDB's are not asked for.
func TestServiceSecretsWithYggdrasil(t *testing.T) {
	names := func(c *Config) []string {
		var out []string
		for _, s := range c.ServiceSecrets() {
			out = append(out, s.Name)
		}
		return out
	}
	c := &Config{Indexers: Indexers{List: []Indexer{{Name: "main"}, {Name: "feed", NoKey: true}}}}
	if !slices.Contains(names(c), EnvTMDBAPIKey) || !slices.Contains(names(c), EnvTVDBAPIKey) {
		t.Errorf("direct: %v", names(c))
	}
	c.Metadata.URL = "http://yggdrasil:8080"
	if got := names(c); !slices.Equal(got, []string{"RATATOSK_INDEXER_MAIN_API_KEY"}) {
		t.Errorf("yggdrasil: %v", got)
	}
}
