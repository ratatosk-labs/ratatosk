package importer

import (
	"cmp"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"ratatosk/internal/library"
	"ratatosk/internal/parse"
)

// Subtitle files players read (Sonarr SubtitleFileExtensions, plus PGS .sup).
var subtitleExts = []string{".srt", ".ass", ".ssa", ".vtt", ".sub", ".idx", ".sup", ".smi"}

type subtitle struct {
	path, lang, ext string
	tags            []string
}

// importSubtitles is Sonarr SubtitleService.ImportFiles, always on (SPEC §8;
// Sonarr's "Import Extra Files" is a setting): the subtitle files in the
// video's folder and below that belong to it go next to the placed video at
// dst, named "<video>[.<copy>][.<lang>][.<tags>].<ext>". A subtitle belongs
// to the video when its name starts with the video's, when it names the same
// season and episodes ("Subs/Show.S01E02/2_English.srt"), or, when nothing
// matched that way, when the video is the folder's only one. Files from a
// download are linked or copied as the video was; none is put over another.
func importSubtitles(mode, downloads, src, dst string) []string {
	dir := filepath.Dir(src)
	atRoot := filepath.Clean(dir) == filepath.Clean(downloads) // a lone file in the downloads folder
	var subs []subtitle
	videos := 0
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return nil
		case d.IsDir():
			if atRoot && p != dir {
				return filepath.SkipDir
			}
		case slices.Contains(subtitleExts, strings.ToLower(filepath.Ext(p))):
			lang, tags := parse.SubtitleLanguage(d.Name())
			subs = append(subs, subtitle{path: p, lang: lang, ext: filepath.Ext(p), tags: tags})
		case isVideo("", d.Name()) && !library.IsSample(d.Name()):
			videos++
		}
		return nil
	})
	if len(subs) == 0 {
		return nil
	}
	own := strings.ToLower(stem(filepath.Base(src)))
	info, _ := parse.Path("series", src)
	var matched []subtitle
	for _, s := range subs {
		if strings.HasPrefix(strings.ToLower(stem(filepath.Base(s.path))), own) {
			matched = append(matched, s)
			continue
		}
		if info == nil || len(info.Episodes) == 0 {
			continue
		}
		if r, ok := parse.Path("series", s.path); ok && len(r.Episodes) > 0 &&
			slices.Equal(r.Seasons, info.Seasons) && slices.Equal(r.Episodes, info.Episodes) {
			matched = append(matched, s)
		}
	}
	if len(matched) == 0 && !atRoot && videos == 1 {
		matched = subs // the folder's only video: every subtitle is its
	}

	// copies of one language, tags and extension are numbered (Sonarr GetSuffix)
	key := func(s subtitle) string {
		return s.lang + "|" + strings.Join(s.tags, ".") + "|" + strings.ToLower(s.ext)
	}
	count := map[string]int{}
	for _, s := range matched {
		count[key(s)]++
	}
	slices.SortStableFunc(matched, func(a, b subtitle) int { return cmp.Compare(a.path, b.path) })
	copyNo := map[string]int{}
	base := stem(dst)
	var placed []string
	for _, s := range matched {
		k := key(s)
		copyNo[k]++
		suffix := ""
		if count[k] > 1 {
			suffix += "." + strconv.Itoa(copyNo[k])
		}
		if s.lang != "" {
			suffix += "." + s.lang
		}
		if len(s.tags) > 0 {
			suffix += "." + strings.Join(s.tags, ".")
		}
		target := base + suffix + s.ext
		if _, err := os.Lstat(target); err == nil {
			slog.Warn("subtitle not imported: the target exists", "from", s.path, "to", target)
			continue
		}
		var err error
		if mode == "copy" {
			err = copyFile(s.path, target)
		} else if err = link(s.path, target); err != nil {
			err = copyFile(s.path, target)
		}
		if err != nil {
			slog.Warn("subtitle not imported", "from", s.path, "to", target, "err", err)
			continue
		}
		placed = append(placed, filepath.Base(target))
	}
	return placed
}

func stem(name string) string { return strings.TrimSuffix(name, filepath.Ext(name)) }
