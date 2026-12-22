// Package quality defines the Sonarr and Radarr qualities. Names, sources,
// resolutions and modifiers match upstream exactly: TRaSH profiles and custom
// formats reference them.
package quality

// Definition is one quality. Source and Modifier use the upstream enum names
// of the app the quality belongs to.
type Definition struct {
	Name       string
	Source     string
	Resolution int
	Modifier   string // Radarr only
}

// Series qualities, from Sonarr src/NzbDrone.Core/Qualities/Quality.cs.
var Series = []Definition{
	{"Unknown", "Unknown", 0, ""},
	{"SDTV", "Television", 480, ""},
	{"DVD", "DVD", 480, ""},
	{"WEBDL-480p", "Web", 480, ""},
	{"WEBRip-480p", "WebRip", 480, ""},
	{"Bluray-480p", "Bluray", 480, ""},
	{"Bluray-576p", "Bluray", 576, ""},
	{"HDTV-720p", "Television", 720, ""},
	{"WEBDL-720p", "Web", 720, ""},
	{"WEBRip-720p", "WebRip", 720, ""},
	{"Bluray-720p", "Bluray", 720, ""},
	{"HDTV-1080p", "Television", 1080, ""},
	{"WEBDL-1080p", "Web", 1080, ""},
	{"WEBRip-1080p", "WebRip", 1080, ""},
	{"Bluray-1080p", "Bluray", 1080, ""},
	{"Bluray-1080p Remux", "BlurayRaw", 1080, ""},
	{"HDTV-2160p", "Television", 2160, ""},
	{"WEBDL-2160p", "Web", 2160, ""},
	{"WEBRip-2160p", "WebRip", 2160, ""},
	{"Bluray-2160p", "Bluray", 2160, ""},
	{"Bluray-2160p Remux", "BlurayRaw", 2160, ""},
	{"Raw-HD", "TelevisionRaw", 1080, ""},
}

// Movie qualities, from Radarr src/NzbDrone.Core/Qualities/Quality.cs.
var Movie = []Definition{
	{"Unknown", "UNKNOWN", 0, ""},
	{"WORKPRINT", "WORKPRINT", 0, ""},
	{"CAM", "CAM", 0, ""},
	{"TELESYNC", "TELESYNC", 0, ""},
	{"TELECINE", "TELECINE", 0, ""},
	{"DVDSCR", "DVD", 480, "SCREENER"},
	{"REGIONAL", "DVD", 480, "REGIONAL"},
	{"SDTV", "TV", 480, ""},
	{"DVD", "DVD", 0, ""},
	{"DVD-R", "DVD", 480, "REMUX"},
	{"HDTV-720p", "TV", 720, ""},
	{"HDTV-1080p", "TV", 1080, ""},
	{"HDTV-2160p", "TV", 2160, ""},
	{"WEBDL-480p", "WEBDL", 480, ""},
	{"WEBDL-720p", "WEBDL", 720, ""},
	{"WEBDL-1080p", "WEBDL", 1080, ""},
	{"WEBDL-2160p", "WEBDL", 2160, ""},
	{"WEBRip-480p", "WEBRIP", 480, ""},
	{"WEBRip-720p", "WEBRIP", 720, ""},
	{"WEBRip-1080p", "WEBRIP", 1080, ""},
	{"WEBRip-2160p", "WEBRIP", 2160, ""},
	{"Bluray-480p", "BLURAY", 480, ""},
	{"Bluray-576p", "BLURAY", 576, ""},
	{"Bluray-720p", "BLURAY", 720, ""},
	{"Bluray-1080p", "BLURAY", 1080, ""},
	{"Bluray-2160p", "BLURAY", 2160, ""},
	{"Remux-1080p", "BLURAY", 1080, "REMUX"},
	{"Remux-2160p", "BLURAY", 2160, "REMUX"},
	{"BR-DISK", "BLURAY", 1080, "BRDISK"},
	{"Raw-HD", "TV", 1080, "RAWHD"},
}

// For returns the definitions for a library kind ("series" or "movie").
func For(kind string) []Definition {
	if kind == "movie" {
		return Movie
	}
	return Series
}

// Find returns the named quality of kind.
func Find(kind, name string) (Definition, bool) {
	for _, d := range For(kind) {
		if d.Name == name {
			return d, true
		}
	}
	return Definition{}, false
}

// Valid reports whether name is a quality for kind ("series" or "movie").
func Valid(kind, name string) bool {
	if kind != "series" && kind != "movie" {
		return false
	}
	_, ok := Find(kind, name)
	return ok
}

// SourceOrder ranks the QualitySource enum of kind's app, as upstream orders it.
func SourceOrder(kind string) map[string]int {
	names := []string{"Unknown", "Television", "TelevisionRaw", "Web", "WebRip", "DVD", "Bluray", "BlurayRaw"}
	if kind == "movie" {
		names = []string{"UNKNOWN", "CAM", "TELESYNC", "TELECINE", "WORKPRINT", "DVD", "TV", "WEBDL", "WEBRIP", "BLURAY"}
	}
	m := map[string]int{}
	for i, n := range names {
		m[n] = i
	}
	return m
}
