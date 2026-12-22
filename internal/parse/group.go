package parse

import (
	"strconv"
	"strings"

	"github.com/dlclark/regexp2/v2"
)

// ParseReleaseGroup is ReleaseGroupParser.ParseReleaseGroup; "" means none.
func ParseReleaseGroup(kind, title string) string {
	return appFor(kind).parseReleaseGroup(title)
}

func (a *app) parseReleaseGroup(title string) string {
	title = a.removeFileExtension(strings.TrimSpace(title))
	for _, r := range a.preSub {
		if r.tryReplace(&title) {
			break
		}
	}
	title = a.websitePrefix.replace(title)
	title = a.cleanTorrentSuffix.replace(title)

	if m := match(a.gAnime, title); m != nil {
		return group(m, "subgroup").String()
	}
	title = a.gClean.replace(title)

	// Sonarr checks the bracketed exception list first, Radarr the exact one.
	first, second := a.gException, a.gExceptionExact
	if a.movie {
		first, second = second, first
	}
	for _, re := range []*regexp2.Regexp{first, second} {
		if m := lastMatch(re, title); m != nil {
			return group(m, "releasegroup").String()
		}
	}
	if m := lastMatch(a.gRelease, title); m != nil {
		g := group(m, "releasegroup").String()
		if _, err := strconv.Atoi(g); err == nil || isMatch(a.gInvalid, g) {
			return ""
		}
		return g
	}
	return ""
}
