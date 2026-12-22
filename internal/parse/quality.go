package parse

import (
	"strconv"
	"strings"

	"ratatosk/internal/quality"
)

// ParseQuality is QualityParser.ParseQuality of Sonarr (series) or Radarr (movie).
func ParseQuality(kind, name string) Quality {
	return appFor(kind).parseQuality(name)
}

func (a *app) parseQuality(name string) Quality {
	name = strings.TrimSpace(name)
	if name == "" {
		return Quality{Name: "Unknown", Version: 1}
	}
	q := a.parseQualityName(name)
	if q.Name == "Unknown" && !strings.ContainsRune(name, 0) {
		q.Name = a.qualityForExtension(pathExtension(name))
	}
	if q.Resolution == 0 {
		q.Resolution = mustFind(a.kind(), q.Name).Resolution
	}
	return q
}

// q picks the Sonarr or Radarr name of a quality whose names differ.
func (a *app) q(series, movie string) string {
	if a.movie {
		return movie
	}
	return series
}

func (a *app) parseQualityName(name string) Quality {
	normalized := strings.TrimSpace(strings.ReplaceAll(name, "_", " "))
	res := a.qualityModifiers(name, normalized)
	set := func(n string) Quality { res.Name = n; return res }

	var sourceMatch = lastMatch(a.qSource, normalized)
	src := func(g string) bool { return sourceMatch != nil && ok(group(sourceMatch, g)) }
	resolution := a.parseResolution(normalized)
	codec := match(a.qCodec, normalized)
	remux := isMatch(a.qRemux, normalized) || (a.movie && isMatch(a.qGermanRemux, normalized))
	brDisk := a.movie && isMatch(a.qBRDisk, normalized)
	has := func(s string) bool { return strings.Contains(strings.ToLower(normalized), s) }
	remuxName := func(r int) string {
		if a.movie {
			return "Remux-" + strconv.Itoa(r) + "p"
		}
		return "Bluray-" + strconv.Itoa(r) + "p Remux"
	}

	if isMatch(a.qRawHD, normalized) && !brDisk {
		return set("Raw-HD")
	}

	if sourceMatch != nil {
		switch {
		case src("bluray"):
			switch {
			case brDisk:
				return set("BR-DISK")
			case ok(group(codec, "xvid")) || ok(group(codec, "divx")):
				return set("Bluray-480p")
			case resolution == 2160:
				if remux {
					return set(remuxName(2160))
				}
				return set("Bluray-2160p")
			case resolution == 1080:
				if remux {
					return set(remuxName(1080))
				}
				return set("Bluray-1080p")
			case a.movie && resolution == 720:
				return set("Bluray-720p")
			case resolution == 576:
				return set("Bluray-576p")
			case resolution == 360 || resolution == 480 || resolution == 540:
				return set("Bluray-480p")
			case remux && resolution != 720:
				return set(remuxName(1080))
			}
			return set("Bluray-720p")
		case src("webdl"):
			switch {
			case resolution == 2160:
				return set("WEBDL-2160p")
			case resolution == 1080:
				return set("WEBDL-1080p")
			case resolution == 720 || strings.Contains(name, "[WEBDL]"):
				return set("WEBDL-720p")
			}
			return set("WEBDL-480p")
		case src("webrip"):
			switch resolution {
			case 2160:
				return set("WEBRip-2160p")
			case 1080:
				return set("WEBRip-1080p")
			case 720:
				return set("WEBRip-720p")
			}
			return set("WEBRip-480p")
		case a.movie && src("scr"):
			return set("DVDSCR")
		case a.movie && src("cam"):
			return set("CAM")
		case a.movie && src("ts"):
			res.Resolution = resolution // Radarr keeps the parsed resolution for TELESYNC
			return set("TELESYNC")
		case a.movie && src("tc"):
			return set("TELECINE")
		case a.movie && src("wp"):
			return set("WORKPRINT")
		case a.movie && src("regional"):
			return set("REGIONAL")
		case src("hdtv"):
			switch {
			case isMatch(a.qMPEG2, normalized):
				return set("Raw-HD")
			case resolution == 2160:
				return set("HDTV-2160p")
			case resolution == 1080:
				return set("HDTV-1080p")
			case resolution == 720 || strings.Contains(name, "[HDTV]"):
				return set("HDTV-720p")
			}
			return set("SDTV")
		case src("bdrip") || src("brrip"):
			switch {
			case resolution == 720:
				return set("Bluray-720p")
			case resolution == 1080:
				return set("Bluray-1080p")
			case resolution == 2160:
				return set("Bluray-2160p")
			case a.movie && resolution == 576:
				return set("Bluray-576p")
			}
			return set("Bluray-480p")
		case a.movie && src("dvdr"):
			return set("DVD-R")
		case src("dvd"):
			return set("DVD")
		case src("pdtv") || src("sdtv") || src("dsr") || src("tvrip"):
			switch {
			case resolution == 1080 || has("1080p"):
				return set("HDTV-1080p")
			case resolution == 720 || has("720p") || isMatch(a.qHighDefPdtv, normalized):
				return set("HDTV-720p")
			}
			return set("SDTV")
		}
	}

	if sourceMatch == nil && remux && resolution != 0 {
		switch resolution {
		case 480:
			return set("Bluray-480p")
		case 720:
			return set("Bluray-720p")
		case 2160:
			return set(remuxName(2160))
		case 1080:
			return set(remuxName(1080))
		}
	}

	sd := resolution == 360 || resolution == 480 || resolution == 540 || resolution == 576

	if isMatch(a.qAnimeBluray, normalized) {
		switch {
		case sd || has("480p"):
			return set("DVD")
		case resolution == 1080 || has("1080p"):
			if remux {
				return set(remuxName(1080))
			}
			return set("Bluray-1080p")
		case resolution == 2160 || has("2160p"):
			if remux {
				return set(remuxName(2160))
			}
			return set("Bluray-2160p")
		case remux && resolution != 720:
			return set(remuxName(1080))
		}
		return set("Bluray-720p")
	}

	if isMatch(a.qAnimeWebDL, normalized) {
		switch {
		case sd || has("480p"):
			return set("WEBDL-480p")
		case resolution == 1080 || has("1080p"):
			return set("WEBDL-1080p")
		case resolution == 2160 || has("2160p"):
			return set("WEBDL-2160p")
		}
		return set("WEBDL-720p")
	}

	if resolution != 0 {
		var source quality.Definition
		modifier := ""
		if remux {
			if a.movie {
				source, modifier = quality.Definition{Source: "BLURAY"}, "REMUX"
			} else {
				source = quality.Definition{Source: "BlurayRaw"}
			}
		} else if extQ := a.qualityForExtension(pathExtension(name)); extQ != "Unknown" {
			source, _ = quality.Find(a.kind(), extQ)
		}
		target := resolution
		fallback := map[int]string{2160: "HDTV-2160p", 1080: "HDTV-1080p", 720: "HDTV-720p"}[resolution]
		if sd {
			target, fallback = 480, "SDTV"
		}
		if fallback != "" {
			if source.Source == "" {
				return set(fallback)
			}
			return set(a.findBySourceAndResolution(source.Source, target, modifier))
		}
	}

	if ok(group(codec, "x264")) {
		return set("SDTV")
	}
	if a.movie && has("848x480") || !a.movie && strings.Contains(normalized, "848x480") {
		switch {
		case strings.Contains(normalized, "dvd"):
			return set("DVD")
		case has("bluray"):
			return set("Bluray-480p")
		}
		return set("SDTV")
	}
	if has("1280x720") {
		if has("bluray") {
			return set("Bluray-720p")
		}
		return set("HDTV-720p")
	}
	if has("1920x1080") {
		if has("bluray") {
			return set("Bluray-1080p")
		}
		return set("HDTV-1080p")
	}
	for _, r := range []string{"720", "1080", "2160"} {
		if has("bluray" + r + "p") {
			return set("Bluray-" + r + "p")
		}
	}
	if m := match(a.qOtherSource, normalized); m != nil {
		switch {
		case ok(group(m, "sdtv")):
			return set("SDTV")
		case ok(group(m, "hdtv")):
			return set("HDTV-720p")
		}
	}
	return set("Unknown")
}

func (a *app) kind() string {
	if a.movie {
		return "movie"
	}
	return "series"
}

func (a *app) parseResolution(name string) int {
	m := match(a.qResolution, name)
	alt := match(a.qAltResolution, name)
	for _, r := range []int{360, 480, 540, 576, 720, 1080, 2160} {
		if ok(group(m, "R"+strconv.Itoa(r)+"p")) {
			return r
		}
	}
	if ok(group(alt, "R2160p")) {
		return 2160
	}
	return 0
}

func (a *app) qualityModifiers(name, normalized string) Quality {
	q := Quality{Name: "Unknown", Version: 1}
	version := 0
	if m := match(a.qVersion, normalized); m != nil {
		version, _ = strconv.Atoi(group(m, "version").String())
		q.Version = version
	}
	bump := func() {
		if version > 0 {
			q.Version = version + 1
		} else {
			q.Version = 2
		}
	}
	if isMatch(a.qProper, normalized) {
		bump()
	}
	if isMatch(a.qRepack, normalized) {
		bump()
		q.Repack = true
	}
	q.Real = len(matches(a.qReal, name))
	return q
}

// findBySourceAndResolution is QualityFinder.FindBySourceAndResolution.
func (a *app) findBySourceAndResolution(source string, resolution int, modifier string) string {
	defs := quality.For(a.kind())
	for _, d := range defs {
		if d.Source == source && d.Resolution == resolution && d.Modifier == modifier {
			return d.Name
		}
	}
	order := quality.SourceOrder(a.kind())
	rank := func(s string) int { return order[s] }
	if a.movie {
		var unknownRes []quality.Definition
		for _, d := range defs {
			if d.Source == source && d.Resolution == 0 && d.Modifier == modifier && d.Name != "Unknown" {
				unknownRes = append(unknownRes, d)
			}
		}
		for _, d := range unknownRes {
			if len(unknownRes) == 1 || rank(d.Source) >= rank(source) {
				return d.Name
			}
		}
	} else if resolution < 720 {
		switch source {
		case "Television":
			return "SDTV"
		case "Web":
			return "WEBDL-480p"
		case "WebRip":
			return "WEBRip-480p"
		}
	}
	best := ""
	for _, d := range defs {
		if d.Resolution != resolution || (a.movie && d.Modifier != modifier) || rank(d.Source) < rank(source) {
			continue
		}
		if best == "" || rank(d.Source) < rank(mustFind(a.kind(), best).Source) {
			best = d.Name
		}
	}
	if best == "" {
		return "Unknown"
	}
	return best
}

func mustFind(kind, name string) quality.Definition {
	d, _ := quality.Find(kind, name)
	return d
}
