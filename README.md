<p align="center">
  <img src="docs/logo.svg" alt="ratatosk logo" width="96">
</p>
<h1 align="center">ratatosk</h1>
<p align="center">
  <a href="https://ratatosk.tv"><img src="https://img.shields.io/badge/website-ratatosk.tv-1b1f1d" alt="website: ratatosk.tv"></a>
  <img src="https://img.shields.io/badge/status-early%20development-c4552d" alt="status: early development">
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-GPL--3.0-1b1f1d" alt="license: GPL-3.0"></a>
</p>

Your media, made small: a self-hosted manager for movies, series and anime from usenet. It finds NZB
releases on your Newznab indexers, scores them with TRaSH Guides, sends them to SABnzbd or NZBGet and
imports the results.

## Usage

```
ratatosk serve [--config /config/ratatosk.yaml] [--data-dir DIR]
ratatosk validate FILE      # full config check for CI; non-zero exit on error
ratatosk reset-admin        # delete the local admin; the next start logs a new setup code
ratatosk version
```

On NixOS the flake's module runs it as a service, with the config as Nix (`settings`) or a file of
your own (`configFile`), and secrets from `environmentFile`:

```nix
# flake inputs: ratatosk.url = "github:ratatosk-labs/ratatosk";  modules: ratatosk.nixosModules.default
services.ratatosk = {
  enable = true;
  group = "media"; # shared with the download client, for hardlinks
  environmentFile = "/run/secrets/ratatosk.env";
  settings = { server.publicURL = "https://ratatosk.example.com"; /* … as ratatosk.yaml */ };
};
```

`nix build` builds the binary with the web UI embedded.

Login: without an `auth` section ratatosk has one local admin. The first start logs a
setup code; open ratatosk, enter it and choose a password. `auth.issuer` and friends switch to OIDC;
`auth.mode: none` turns login off (trusted networks only).

Settings live in one YAML file (examples in `testdata/config/valid/`), secrets in
environment variables (`RATATOSK_*`). The application never writes the config file and reloads it on change.
What the file and environment leave out can be set in the UI instead: quality profiles on
the Profiles page, the indexers' and download clients' keys on the Status page.

Indexers are listed in the config with their limits; the Status page shows each one's state
(ok, limited, paused, bad config, not set up) and how much of its limits is used:

```yaml
indexers:
  rssInterval: 15m
  list:
    - name: main                        # key: RATATOSK_INDEXER_MAIN_API_KEY or the Status page
      url: https://indexer.example.com/api
      limits: { queries: 100, grabs: 50 } # per 24h; 0 or left out: no limit
    - name: anime                       # an indexer that asks for no API key
      url: https://anime.example.org/api
      noKey: true
```

Indexers and download clients are optional, both or neither: without them ratatosk manages the library
you already have (Library Import, metadata, renaming) and downloads nothing
(`testdata/config/valid/library-only.yaml`).

Metadata (TMDB, TheTVDB, XEM) comes from the public yggdrasil server at https://ygg.ratatosk.tv, so no
API keys are needed. To ask the services directly with your own keys instead, set `metadata: { url: "" }`
and give `RATATOSK_TMDB_API_KEY` (and optionally `RATATOSK_TVDB_API_KEY`) or set them on the Status page.

The library roots (`paths.roots`) are the library: ratatosk keeps items only in folders inside them
and never touches anything outside. An item whose folder is not inside a root, for example when a root
is changed or removed, leaves the library at startup or on reload (its files stay where they are).

Endpoints: `/healthz`, `/readyz`, `/metrics`.

## Development

Requires Nix (`direnv allow` or `nix develop`) and `just`.

```
just dev       # OIDC stub on :5556 + ratatosk with hot reload on :8080, using dev/ratatosk.yaml
just oidc      # only the OIDC stub: pick admin / viewer / outsider, no passwords
just test
just lint
just port-upstream  # re-port Sonarr/Radarr parser regexes + tests at the pinned SHAs
```

The OIDC stub (`test/oidcstub`) is also used in-process by Go tests via `oidcstub.NewServer`.

## License

GPL-3.0. See [LICENSE](LICENSE).
