package config

import (
	"encoding/base64"
	"fmt"
	"strings"
)

// Secrets come from the environment, service secrets else from the Status
// page (filled in by an Overlay). They are never rendered.
type Secrets struct {
	OIDCClientSecret string
	SessionKey       []byte            // empty: ratatosk keeps a generated one in its database
	Indexers         map[string]string // indexer name → API key
	TMDBAPIKey       string            // movie and series metadata
	TVDBAPIKey       string            // empty: TheTVDB off
	TVDBPIN          string            // subscriber PIN, for a user-supported key
	APIKeys          map[string]string // declared key name → its key from RATATOSK_API_KEY_<NAME>; else made in the UI
	Clients          map[string]ClientSecret
	Env              map[string]bool // variables that were set: their secrets cannot be set in the UI
}

type ClientSecret struct {
	APIKey             string // sabnzbd
	Username, Password string // nzbget
}

// Names of the fixed variables.
const (
	EnvOIDCClientSecret = "RATATOSK_OIDC_CLIENT_SECRET"
	EnvSessionKey       = "RATATOSK_SESSION_KEY"
	EnvTMDBAPIKey       = "RATATOSK_TMDB_API_KEY"
	EnvTVDBAPIKey       = "RATATOSK_TVDB_API_KEY"
	EnvTVDBPIN          = "RATATOSK_TVDB_PIN"
)

// APIKeyEnv is the variable of a declared API key.
func APIKeyEnv(name string) string { return "RATATOSK_API_KEY_" + strings.ToUpper(name) }

// IndexerEnv is the variable of an indexer's API key.
func IndexerEnv(name string) string { return "RATATOSK_INDEXER_" + strings.ToUpper(name) + "_API_KEY" }

func clientEnv(name, suffix string) string {
	return "RATATOSK_CLIENT_" + strings.ToUpper(name) + "_" + suffix
}

// IndexerService prefixes an indexer's name in ServiceSecret.Service.
const IndexerService = "indexer:"

// ServiceSecret is a secret a configured service needs: from its variable,
// else settable on the Status page.
type ServiceSecret struct {
	Service  string // "tmdb", "tvdb", a client name, or "indexer:" and an indexer name
	Name     string // its variable
	Label    string // "API key", "Username", "Password", "PIN"
	Optional bool   // unset turns a feature off, nothing is missing (TheTVDB)
}

// ServiceSecrets lists the secrets of the configured services.
func (c *Config) ServiceSecrets() []ServiceSecret {
	var out []ServiceSecret
	for _, ix := range c.Indexers.List {
		if !ix.NoKey {
			out = append(out, ServiceSecret{Service: IndexerService + ix.Name, Name: IndexerEnv(ix.Name), Label: "API key"})
		}
	}
	if c.Metadata.URL == "" { // with a yggdrasil server, its keys are used
		out = append(out, ServiceSecret{Service: "tmdb", Name: EnvTMDBAPIKey, Label: "API key"},
			ServiceSecret{Service: "tvdb", Name: EnvTVDBAPIKey, Label: "API key", Optional: true},
			ServiceSecret{Service: "tvdb", Name: EnvTVDBPIN, Label: "PIN", Optional: true})
	}
	for _, cl := range c.Clients {
		if cl.Type == "nzbget" {
			out = append(out, ServiceSecret{Service: cl.Name, Name: clientEnv(cl.Name, "USERNAME"), Label: "Username"},
				ServiceSecret{Service: cl.Name, Name: clientEnv(cl.Name, "PASSWORD"), Label: "Password"})
		} else {
			out = append(out, ServiceSecret{Service: cl.Name, Name: clientEnv(cl.Name, "API_KEY"), Label: "API key"})
		}
	}
	return out
}

// Secret reads a service secret, or sets it first when set is not nil.
func (c *Config) Secret(s ServiceSecret, set *string) string {
	if name, ok := strings.CutPrefix(s.Service, IndexerService); ok {
		if set != nil {
			if c.Secrets.Indexers == nil {
				c.Secrets.Indexers = map[string]string{}
			}
			c.Secrets.Indexers[name] = *set
		}
		return c.Secrets.Indexers[name]
	}
	if f := map[string]*string{EnvTMDBAPIKey: &c.Secrets.TMDBAPIKey, EnvTVDBAPIKey: &c.Secrets.TVDBAPIKey,
		EnvTVDBPIN: &c.Secrets.TVDBPIN}[s.Name]; f != nil {
		if set != nil {
			*f = *set
		}
		return *f
	}
	cs := c.Secrets.Clients[s.Service]
	f := map[string]*string{"API key": &cs.APIKey, "Username": &cs.Username, "Password": &cs.Password}[s.Label]
	if set != nil {
		*f = *set
		if c.Secrets.Clients == nil {
			c.Secrets.Clients = map[string]ClientSecret{}
		}
		c.Secrets.Clients[s.Service] = cs
	}
	return *f
}

func readSecrets(c *Config, getenv func(string) string, errs []error) (Secrets, []error) {
	s := Secrets{Clients: map[string]ClientSecret{}, Indexers: map[string]string{}, Env: map[string]bool{}}
	get := func(k string) string {
		v := strings.TrimSpace(getenv(k))
		s.Env[k] = v != ""
		return v
	}
	for _, ix := range c.Indexers.List {
		if !ix.NoKey {
			s.Indexers[ix.Name] = get(IndexerEnv(ix.Name))
		}
	}
	s.TMDBAPIKey = get(EnvTMDBAPIKey)
	s.TVDBAPIKey, s.TVDBPIN = get(EnvTVDBAPIKey), get(EnvTVDBPIN)
	s.APIKeys = map[string]string{}
	for _, k := range c.APIKeys {
		s.APIKeys[k.Name] = get(APIKeyEnv(k.Name))
	}
	if c.Auth.Mode == AuthOIDC {
		if s.OIDCClientSecret = get(EnvOIDCClientSecret); s.OIDCClientSecret == "" {
			errs = append(errs, fmt.Errorf("%s is unset", EnvOIDCClientSecret))
		}
	}
	if raw := get(EnvSessionKey); raw != "" {
		key, err := base64.StdEncoding.DecodeString(raw)
		if err != nil {
			key, err = base64.RawURLEncoding.DecodeString(strings.TrimRight(raw, "="))
		}
		switch {
		case err != nil:
			errs = append(errs, fmt.Errorf("%s is not valid base64", EnvSessionKey))
		case len(key) < 32:
			errs = append(errs, fmt.Errorf("%s must decode to at least 32 bytes, got %d (generate with: openssl rand -base64 32)", EnvSessionKey, len(key)))
		}
		s.SessionKey = key
	}
	for _, cl := range c.Clients {
		var cs ClientSecret
		switch cl.Type {
		case "sabnzbd":
			cs.APIKey = get(clientEnv(cl.Name, "API_KEY"))
		case "nzbget":
			cs.Username, cs.Password = get(clientEnv(cl.Name, "USERNAME")), get(clientEnv(cl.Name, "PASSWORD"))
		}
		s.Clients[cl.Name] = cs
	}
	return s, errs
}
