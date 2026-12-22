package tracks

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Video is the first video track, in ffprobe's terms.
type Video struct {
	Format   string `json:"format"`             // ffprobe codec name: h264, hevc, av1, ...
	CodecID  string `json:"codecId,omitempty"`  // FourCC of MPEG-4 Part 2 (XviD, DivX)
	BitDepth int    `json:"bitDepth,omitempty"` // 0 when unknown
	// HDR is Sonarr's VideoDynamicRangeType without HDR10+ (in frames only):
	// DV, DV HDR10, DV HLG, DV SDR, HDR10, HLG or "".
	HDR    string `json:"hdr,omitempty"`
	ThreeD bool   `json:"3d,omitempty"`
}

// AudioStream is one audio track; the first is the primary one.
type AudioStream struct {
	Format   string `json:"format"`            // ffprobe codec name: aac, ac3, eac3, truehd, dts, ...
	CodecID  string `json:"codecId,omitempty"` // Matroska codec id of AAC and DTS (profile hints)
	Channels int    `json:"channels,omitempty"`
	Language string `json:"language,omitempty"` // as tagged, "" when untagged
}

// The formatting below is Sonarr's MediaInfoFormatter (v5.0.0.3119). What
// ffprobe reads from the audio frames (Atmos, DTS profiles) and video frames
// (HDR10+) is taken from the release name instead.

func (t Tracks) primary() *AudioStream {
	if len(t.AudioStreams) == 0 {
		return nil
	}
	return &t.AudioStreams[0]
}

var (
	atmosRe   = regexp.MustCompile(`(?i)\batmos\b`)
	dtsXRe    = regexp.MustCompile(`(?i)\bDTS[-. :]?X\b`)
	dtsMARe   = regexp.MustCompile(`(?i)\bDTS[-. ]?(?:HD[-. ]?)?MA\b`)
	dtsHRARe  = regexp.MustCompile(`(?i)\bDTS[-. ]?HD[-. ]?(?:HRA?|HI[-. ]?RES)\b`)
	dtsESRe   = regexp.MustCompile(`(?i)\bDTS[-. ]?ES\b`)
	hdr10PRe  = regexp.MustCompile(`(?i)\bHDR10(?:\+|P(?:lus)?\b)`)
	extension = regexp.MustCompile(`\.[a-z0-9]{2,4}$`)
)

// AudioCodec is {MediaInfo AudioCodec}.
func (t Tracks) AudioCodec(scene string) string {
	a := t.primary()
	if a == nil || a.Format == "" {
		return ""
	}
	switch f := a.Format; {
	case f == "truehd":
		if atmosRe.MatchString(scene) {
			return "TrueHD Atmos"
		}
		return "TrueHD"
	case f == "flac":
		return "FLAC"
	case f == "dts":
		switch {
		case dtsXRe.MatchString(scene):
			return "DTS-X"
		case a.CodecID == "A_DTS/LOSSLESS" || dtsMARe.MatchString(scene):
			return "DTS-HD MA"
		case a.CodecID == "A_DTS/EXPRESS":
			return "DTS Express"
		case dtsHRARe.MatchString(scene):
			return "DTS-HD HRA"
		case dtsESRe.MatchString(scene):
			return "DTS-ES"
		}
		return "DTS"
	case f == "eac3":
		if atmosRe.MatchString(scene) {
			return "EAC3 Atmos"
		}
		return "EAC3"
	case f == "ac3":
		return "AC3"
	case f == "aac":
		if a.CodecID == "A_AAC/MPEG4/LC/SBR" {
			return "HE-AAC"
		}
		return "AAC"
	case f == "mp3":
		return "MP3"
	case f == "mp2":
		return "MP2"
	case f == "opus":
		return "Opus"
	case strings.HasPrefix(f, "pcm_") || strings.HasPrefix(f, "adpcm_"):
		return "PCM"
	case f == "vorbis":
		return "Vorbis"
	case f == "wmav1" || f == "wmav2" || f == "wmapro":
		return "WMA"
	default:
		return f
	}
}

// AudioChannels is {MediaInfo AudioChannels}: ffprobe's default layout for
// the channel count ("5.1(side)" → 5.1; mono, stereo and quad have no
// position and print the count).
func (t Tracks) AudioChannels() string {
	a := t.primary()
	if a == nil || a.Channels == 0 {
		return ""
	}
	switch a.Channels {
	case 6:
		return "5.1"
	case 7:
		return "6.1"
	case 8:
		return "7.1"
	}
	return strconv.Itoa(a.Channels) + ".0"
}

// VideoCodec is {MediaInfo VideoCodec}; x264/x265 versus AVC/h264 comes
// from the release name, as in Sonarr.
func (t Tracks) VideoCodec(scene string) string {
	v := t.Video
	if v == nil || v.Format == "" {
		return ""
	}
	scene = extension.ReplaceAllString(scene, "")
	pick := func(tokens ...string) string {
		for _, tok := range tokens {
			if strings.Contains(strings.ToLower(scene), strings.ToLower(tok)) {
				return tok
			}
		}
		return tokens[len(tokens)-1]
	}
	switch f := v.Format; {
	case f == "h264":
		return pick("AVC", "x264", "h264")
	case f == "hevc":
		return pick("HEVC", "x265", "h265")
	case f == "vvc":
		return pick("VVC", "x266", "h266")
	case f == "mpeg2video":
		return "MPEG2"
	case f == "mpeg1video":
		return "MPEG"
	case f == "mpeg4":
		switch strings.ToUpper(v.CodecID) {
		case "XVID":
			return "XviD"
		case "DIV3", "DX50", "DIVX":
			return "DivX"
		}
		return ""
	case f == "vc1":
		return "VC1"
	case f == "av1":
		return "AV1"
	case f == "vp8" || f == "vp9":
		return strings.ToUpper(f)
	case f == "wmv1" || f == "wmv2" || f == "wmv3":
		return "WMV"
	default:
		return f
	}
}

// VideoBitDepth is {MediaInfo VideoBitDepth} (8 when unknown).
func (t Tracks) VideoBitDepth() string {
	if t.Video == nil {
		return ""
	}
	return strconv.Itoa(cmpOr(t.Video.BitDepth, 8))
}

// DynamicRangeType is {MediaInfo VideoDynamicRangeType}.
func (t Tracks) DynamicRangeType(scene string) string {
	if t.Video == nil {
		return ""
	}
	h := t.Video.HDR
	if (h == "HDR10" || h == "DV HDR10") && hdr10PRe.MatchString(scene) {
		return h + "Plus"
	}
	return h
}

// DynamicRange is {MediaInfo VideoDynamicRange}.
func (t Tracks) DynamicRange() string {
	if t.Video == nil || t.Video.HDR == "" {
		return ""
	}
	return "HDR"
}

// AudioLanguages is {MediaInfo AudioLanguages} ("[JA+EN]", nothing for
// English only); all keeps English only (AudioLanguagesAll).
func (t Tracks) AudioLanguages() string { return languagesToken(t.audioLangs(), true) }

func (t Tracks) AudioLanguagesAll() string { return languagesToken(t.audioLangs(), false) }

func (t Tracks) audioLangs() []string {
	var l []string
	for _, a := range t.AudioStreams {
		l = append(l, a.Language)
	}
	return l
}

func languagesToken(langs []string, skipEnglishOnly bool) string {
	var out []string
	for _, l := range langs {
		if c := Code(l); c != "?" && !slices.Contains(out, strings.ToUpper(c)) {
			out = append(out, strings.ToUpper(c))
		}
	}
	if len(out) == 0 || skipEnglishOnly && len(out) == 1 && out[0] == "EN" {
		return ""
	}
	return "[" + strings.Join(out, "+") + "]"
}

// SubtitleLanguages is {MediaInfo SubtitleLanguages}.
func (t Tracks) SubtitleLanguages() string { return languagesToken(t.Subs, false) }

func cmpOr(a, b int) int {
	if a != 0 {
		return a
	}
	return b
}
