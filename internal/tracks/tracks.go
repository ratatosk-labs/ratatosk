// Package tracks reads the audio and subtitle languages of video files: the
// tracks inside MKV/WebM and MP4 containers, and subtitle files next to them.
// Only headers are read; other containers are unsupported.
package tracks

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/text/language"
)

// Tracks lists distinct languages as two-letter codes, "?" for untagged,
// and the media info of the video and audio tracks.
type Tracks struct {
	Audio []string `json:"audio,omitempty"`
	Subs  []string `json:"subs,omitempty"`
	// Media info for file names (Sonarr/Radarr MediaInfo tokens).
	Video        *Video        `json:"video,omitempty"`
	AudioStreams []AudioStream `json:"audioStreams,omitempty"`
}

var ErrUnsupported = errors.New("container not supported")

// ErrTruncated: the file is shorter than its container says (an incomplete
// download or copy). Probe still returns the tracks it could read.
var ErrTruncated = errors.New("file is cut off")

// Probe reads the track languages of a video file.
func Probe(path string) (Tracks, error) {
	var parse func(*os.File) (Tracks, error)
	var declared func(*os.File) int64
	switch strings.ToLower(filepath.Ext(path)) {
	case ".mkv", ".mk3d", ".webm":
		parse, declared = probeMKV, mkvSize
	case ".mp4", ".m4v", ".mov":
		parse, declared = probeMP4, mp4Size
	default:
		return Tracks{}, ErrUnsupported
	}
	f, err := os.Open(path)
	if err != nil {
		return Tracks{}, err
	}
	defer f.Close()
	// The content decides, not the name: players do the same, so an MPEG-TS
	// saved as .mp4 plays and is not a problem (just not read).
	head := make([]byte, 189)
	n, _ := f.ReadAt(head, 0)
	switch {
	case n >= 4 && binary.BigEndian.Uint32(head) == idEBML:
		parse, declared = probeMKV, mkvSize
	case n >= 8 && slices.Contains([]string{"ftyp", "moov", "mdat", "free", "skip", "wide"}, string(head[4:8])):
		parse, declared = probeMP4, mp4Size
	case n == 189 && head[0] == 0x47 && head[188] == 0x47: // MPEG-TS sync bytes
		return Tracks{}, ErrUnsupported
	}
	t, err := parse(f)
	if fi, serr := f.Stat(); serr == nil {
		if want := declared(f); want > fi.Size() {
			return t, fmt.Errorf("%w: %d of %d bytes", ErrTruncated, fi.Size(), want)
		}
	}
	return t, err
}

func (t *Tracks) add(audio bool, code string) {
	l := &t.Subs
	if audio {
		l = &t.Audio
	}
	if !slices.Contains(*l, code) {
		*l = append(*l, code)
	}
}

// ISO 639-2/B codes that x/text does not know.
var bibliographic = map[string]string{
	"alb": "sq", "arm": "hy", "baq": "eu", "bur": "my", "chi": "zh", "cze": "cs", "dut": "nl", "fre": "fr",
	"geo": "ka", "ger": "de", "gre": "el", "ice": "is", "mac": "mk", "mao": "mi", "may": "ms", "per": "fa",
	"rum": "ro", "slo": "sk", "tib": "bo", "wel": "cy",
}

// Code turns a language tag (ISO 639-1/2, BCP 47) into its two-letter code
// (three letters when there is none); Norwegian variants are "no".
func Code(tag string) string {
	tag = strings.ToLower(strings.ReplaceAll(tag, "_", "-"))
	base, _, _ := strings.Cut(tag, "-")
	if c, ok := bibliographic[base]; ok {
		return c
	}
	b, err := language.ParseBase(base)
	if err != nil {
		return "?"
	}
	switch c := b.String(); c {
	case "und", "mul", "zxx", "mis":
		return "?"
	case "nb", "nn":
		return "no"
	default:
		return c
	}
}

var subtitleExts = []string{".srt", ".ass", ".ssa", ".vtt", ".sub", ".idx", ".sup", ".smi"}

// Tags in subtitle file names that are not languages ("hi" is hearing
// impaired here, as Bazarr and others write it, not Hindi).
var subtitleFlags = []string{"sdh", "hi", "cc", "forced", "foreign", "default", "psdh", "full", "signs"}

var langToken = regexp.MustCompile(`^[a-zA-Z]{2,3}([-_][a-zA-Z0-9]{2,8})?$`)

// Sidecars returns the languages of the subtitle files among names (a
// directory listing) that belong to the video: "<video name>[.<tags>].<ext>".
func Sidecars(video string, names []string) []string {
	stem := strings.TrimSuffix(video, filepath.Ext(video)) + "."
	var t Tracks
	for _, n := range names {
		ext := strings.ToLower(filepath.Ext(n))
		if !strings.HasPrefix(n, stem) || !slices.Contains(subtitleExts, ext) {
			continue
		}
		code := "?"
		for _, tok := range strings.Split(strings.TrimSuffix(n[len(stem)-1:], filepath.Ext(n)), ".") {
			if langToken.MatchString(tok) && !slices.Contains(subtitleFlags, strings.ToLower(tok)) {
				if c := Code(tok); c != "?" {
					code = c
					break
				}
			}
		}
		t.add(false, code)
	}
	return t.Subs
}
