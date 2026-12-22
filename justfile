set dotenv-load := false

# list recipes
default:
    @just --list

# run the OIDC stub and ratatosk (hot reload) with dev/ratatosk.yaml on http://localhost:8080
# (UI as last built; `just web` serves it with hot reload on :5173 after signing in on :8080)
dev: web-build
    #!/usr/bin/env bash
    set -euo pipefail
    set -a; . ./dev/dev.env; [ -f dev/local.env ] && . ./dev/local.env; set +a
    trap 'kill 0' EXIT
    go run ./test/oidcstub/cmd/oidcstub &
    air

# as dev, but with profiles from the Profiles page (dev/ratatosk-ui-profiles.yaml, data in tmp/data-profiles)
dev-profiles: web-build
    #!/usr/bin/env bash
    set -euo pipefail
    set -a; . ./dev/dev.env; [ -f dev/local.env ] && . ./dev/local.env; set +a
    trap 'kill 0' EXIT
    go run ./test/oidcstub/cmd/oidcstub &
    go run ./cmd/ratatosk serve --config dev/ratatosk-ui-profiles.yaml --data-dir tmp/data-profiles

# run only the development OIDC provider on http://localhost:5556 (pick a user, no passwords)
oidc *args:
    go run ./test/oidcstub/cmd/oidcstub {{args}}

# validate a config file using the dev secrets
validate file="dev/ratatosk.yaml":
    set -a && . ./dev/dev.env && set +a && go run ./cmd/ratatosk validate {{file}}

# run all tests
test:
    CGO_ENABLED=1 go test -race ./...

# vet + format check
lint:
    go vet ./...
    test -z "$(gofmt -l .)"

# format go sources
fmt:
    gofmt -w .

# install web dependencies and build the UI into web/dist/app (embedded by the binary)
web-build:
    cd web && pnpm install --frozen-lockfile && pnpm build

# serve the UI with hot reload on http://localhost:5173 (API proxied to :8080)
web:
    cd web && pnpm dev

# build the binary into ./tmp
build: web-build
    go build -o tmp/ratatosk ./cmd/ratatosk

# build the image with ko into the local docker daemon (CI pushes with ko, see .github/workflows)
image: web-build
    VERSION=dev KO_DOCKER_REPO=ko.local ko build --bare --local --platform=linux/amd64 --tags dev ./cmd/ratatosk

# bump pinned inputs (nixpkgs) via tack
bump *pins:
    tack update {{pins}}

# Upstream commits the parser and fixtures are ported from; each must be a release tag
# with a matching linuxserver image below (the differential test oracle).
sonarr_sha := "5c6c271fdabaf3f6dda17511672f1f2ad7596ec5" # v5.0.0.3119
radarr_sha := "e8411014fa1719a9815b24efa1c18c3377abe2c8" # v7.1.1.11035
sonarr_image := "lscr.io/linuxserver/sonarr:develop-version-5.0.0.3119"
radarr_image := "lscr.io/linuxserver/radarr:develop-version-7.1.1.11035"

# re-port Sonarr/Radarr parser regexes and test cases at the SHAs above (bump them first)
port-upstream:
    #!/usr/bin/env bash
    set -euo pipefail
    tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
    get() { # repo sha upstream-path local-path
        mkdir -p "$(dirname "$4")"
        curl -sSfL -o "$4" "https://raw.githubusercontent.com/$1/$2/src/$3"
    }
    for app in sonarr radarr; do
        if [ $app = sonarr ]; then repo=Sonarr/Sonarr sha={{sonarr_sha}}; else repo=Radarr/Radarr sha={{radarr_sha}}; fi
        for f in Parser/Parser Parser/QualityParser Parser/LanguageParser Parser/ReleaseGroupParser \
                 Parser/ParserCommon MediaFiles/FileExtensions; do
            get $repo $sha NzbDrone.Core/$f.cs "$tmp/regex/$app/$(basename $f).cs"
        done
        get $repo $sha NzbDrone.Core/Qualities/Quality.cs "$tmp/fixtures/$app/Quality.cs"
    done
    for f in SingleEpisodeParserFixture MultiEpisodeParserFixture AbsoluteEpisodeNumberParserFixture \
             DailyEpisodeParserFixture SeasonParserFixture MiniSeriesEpisodeParserFixture QualityParserFixture \
             ReleaseGroupParserFixture LanguageParserFixture CrapParserFixture AnimeVersionFixture ParserFixture \
             UnicodeReleaseParserFixture; do
        get Sonarr/Sonarr {{sonarr_sha}} NzbDrone.Core.Test/ParserTests/$f.cs "$tmp/fixtures/sonarr/$f.cs"
    done
    for f in ParserFixture QualityParserFixture ReleaseGroupParserFixture LanguageParserFixture \
             EditionParserFixture AnimeVersionFixture CrapParserFixture; do
        get Radarr/Radarr {{radarr_sha}} NzbDrone.Core.Test/ParserTests/$f.cs "$tmp/fixtures/radarr/$f.cs"
    done
    shas="-sonarr-sha {{sonarr_sha}} -radarr-sha {{radarr_sha}}"
    go run ./test/arrport regex -src "$tmp/regex" $shas -out internal/parse/upstream_gen.go
    go run ./test/arrport fixtures -src "$tmp/fixtures" $shas -out testdata/parse

# compare ratatosk with real Sonarr/Radarr containers (needs docker; pulls the pinned images)
differential *args:
    RATATOSK_SONARR_IMAGE={{sonarr_image}} RATATOSK_RADARR_IMAGE={{radarr_image}} \
        go test -tags differential -count=1 -timeout 30m ./test/differential {{args}}
