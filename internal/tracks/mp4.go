package tracks

import (
	"encoding/binary"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
)

// probeMP4 reads moov/trak/mdia of an ISO BMFF file: the handler type (hdlr)
// says audio or subtitles, the language is elng (BCP 47) or mdhd's packed
// ISO 639-2 code. Boxes it does not need are skipped by seeking.
func probeMP4(f *os.File) (Tracks, error) {
	var t Tracks
	fi, err := f.Stat()
	if err != nil {
		return t, err
	}
	found := false
	err = boxes(f, 0, fi.Size(), func(typ string, off, size int64) error {
		if typ != "moov" {
			return nil
		}
		found = true
		return boxes(f, off, size, func(typ string, off, size int64) error {
			if typ != "trak" {
				return nil
			}
			return boxes(f, off, size, func(typ string, off, size int64) error {
				if typ != "mdia" {
					return nil
				}
				var handler, lang, elng string
				var entry sampleEntry
				err := boxes(f, off, size, func(typ string, off, size int64) error {
					switch typ {
					case "minf":
						var err error
						entry, err = mp4SampleEntry(f, off, size)
						return err
					case "hdlr":
						b, err := readAt(f, off, min(size, 12))
						if err == nil && len(b) == 12 {
							handler = string(b[8:12])
						}
						return err
					case "mdhd":
						b, err := readAt(f, off, min(size, 34))
						if err != nil || len(b) < 24 {
							return err
						}
						i := 20 // version 0: 32-bit times
						if b[0] == 1 {
							i = 32
						}
						if len(b) >= i+2 {
							lang = mdhdLanguage(binary.BigEndian.Uint16(b[i:]))
						}
					case "elng":
						b, err := readAt(f, off, min(size, 64))
						if err == nil && len(b) > 4 {
							elng, _, _ = strings.Cut(string(b[4:]), "\x00")
						}
						return err
					}
					return nil
				})
				if elng != "" {
					lang = elng
				}
				switch handler {
				case "vide":
					if t.Video == nil && entry.video != nil {
						t.Video = entry.video
					}
				case "soun":
					t.add(true, Code(lang))
					t.AudioStreams = append(t.AudioStreams, audioStream(entry.audio, entry.codecID, entry.channels, lang))
				case "sbtl", "subt", "text", "clcp":
					t.add(false, Code(lang))
				}
				return err
			})
		})
	})
	if err == nil && !found {
		err = errors.New("mp4: no moov box")
	}
	return t, err
}

// mdhdLanguage unpacks three 5-bit letters; values below 0x400 are old
// Macintosh language codes, 0 being English.
func mdhdLanguage(v uint16) string {
	if v < 0x400 {
		if v == 0 {
			return "eng"
		}
		return "und"
	}
	return string([]byte{byte(v>>10&31) + 0x60, byte(v>>5&31) + 0x60, byte(v&31) + 0x60})
}

// boxes calls fn with the type, payload offset and payload size of each box
// in [start, start+size).
func boxes(f *os.File, start, size int64, fn func(typ string, off, size int64) error) error {
	end := start + size
	for pos := start; pos+8 <= end; {
		h, err := readAt(f, pos, 16)
		if err != nil {
			return err
		}
		if len(h) < 8 {
			return io.ErrUnexpectedEOF
		}
		n, hdr := int64(binary.BigEndian.Uint32(h)), int64(8)
		switch n {
		case 0:
			n = end - pos
		case 1:
			if len(h) < 16 {
				return io.ErrUnexpectedEOF
			}
			n, hdr = int64(binary.BigEndian.Uint64(h[8:])), 16
		}
		if pos+n > end && start == 0 {
			n = end - pos // a cut-off last box (mdat) at the top level
		}
		if n < hdr || pos+n > end {
			return errors.New("mp4: bad box size")
		}
		if err := fn(string(h[4:8]), pos+hdr, n-hdr); err != nil {
			return err
		}
		pos += n
	}
	return nil
}

func readAt(f *os.File, off, n int64) ([]byte, error) {
	b := make([]byte, n)
	k, err := f.ReadAt(b, off)
	if errors.Is(err, io.EOF) {
		err = nil
	}
	return b[:k], err
}

type sampleEntry struct {
	video    *Video
	audio    string // ffprobe codec name
	codecID  string // DTS profile hint
	channels int
}

// mp4SampleEntry reads the first sample entry of minf/stbl/stsd: the codec,
// and its configuration boxes (codec config, colr, Dolby Vision, AC-3).
func mp4SampleEntry(f *os.File, off, size int64) (sampleEntry, error) {
	var e sampleEntry
	err := boxes(f, off, size, func(typ string, off, size int64) error {
		if typ != "stbl" {
			return nil
		}
		return boxes(f, off, size, func(typ string, off, size int64) error {
			if typ != "stsd" || size < 8 {
				return nil
			}
			first := true
			return boxes(f, off+8, size-8, func(format string, off, size int64) error {
				if !first {
					return nil
				}
				first = false
				if v, ok := mp4Video[format]; ok {
					e.video = &Video{Format: v}
					return mp4VideoConfig(f, e.video, off+78, size-78)
				}
				if a, ok := mp4Audio[format]; ok {
					e.audio, e.codecID = a[0], a[1]
					return mp4AudioConfig(f, &e, off, size)
				}
				return nil
			})
		})
	})
	return e, err
}

var mp4Video = map[string]string{
	"avc1": "h264", "avc3": "h264", "hvc1": "hevc", "hev1": "hevc", "dvh1": "hevc", "dvhe": "hevc",
	"av01": "av1", "vp09": "vp9", "vp08": "vp8", "mp4v": "mpeg4", "vvc1": "vvc", "vvi1": "vvc",
}

// ffprobe codec name and, for DTS, the Matroska codec id of its profile.
var mp4Audio = map[string][2]string{
	"mp4a": {"aac", ""}, "ac-3": {"ac3", ""}, "ec-3": {"eac3", ""}, "mlpa": {"truehd", ""},
	"dtsc": {"dts", ""}, "dtsh": {"dts", ""}, "dtsl": {"dts", "A_DTS/LOSSLESS"}, "dtse": {"dts", "A_DTS/EXPRESS"},
	"dtsx": {"dts", ""}, "fLaC": {"flac", ""}, "Opus": {"opus", ""}, ".mp3": {"mp3", ""},
	"lpcm": {"pcm_s16le", ""}, "sowt": {"pcm_s16le", ""}, "twos": {"pcm_s16be", ""},
}

func mp4VideoConfig(f *os.File, v *Video, off, size int64) error {
	if size <= 0 {
		return nil
	}
	primaries, transfer, depth, dv := 0, 0, 0, -1
	err := boxes(f, off, size, func(typ string, off, size int64) error {
		b, err := readAt(f, off, min(size, 1<<16))
		if err != nil {
			return err
		}
		switch typ {
		case "hvcC":
			var p, t int
			depth, p, t = hevcConfig(b)
			primaries, transfer = cmpOr(primaries, p), cmpOr(transfer, t)
		case "avcC":
			depth = avcConfig(b)
		case "av1C":
			depth = av1Config(b)
		case "colr":
			if len(b) >= 8 && (string(b[:4]) == "nclx" || string(b[:4]) == "nclc") {
				primaries, transfer = int(binary.BigEndian.Uint16(b[4:])), int(binary.BigEndian.Uint16(b[6:]))
			}
		case "dvcC", "dvvC", "dvwC":
			dv = dvCompat(b)
		}
		return nil
	})
	v.BitDepth = depth
	v.HDR = hdrFormat(depth, primaries, transfer, dv)
	return err
}

// mp4AudioConfig reads the channel count of an audio sample entry; AC-3 and
// E-AC-3 entries say 2, their dac3/dec3 box has the layout.
func mp4AudioConfig(f *os.File, e *sampleEntry, off, size int64) error {
	b, err := readAt(f, off, min(size, 28))
	if err != nil || len(b) < 28 {
		return err
	}
	e.channels = int(binary.BigEndian.Uint16(b[16:]))
	skip := int64(28)
	switch binary.BigEndian.Uint16(b[8:]) { // QuickTime sound description versions
	case 1:
		skip += 16
	case 2:
		skip += 36
	}
	if size <= skip {
		return nil
	}
	return boxes(f, off+skip, size-skip, func(typ string, off, size int64) error {
		b, err := readAt(f, off, min(size, 16))
		if err != nil {
			return err
		}
		r := &bitReader{b: b}
		switch {
		case typ == "dac3" && len(b) >= 3:
			r.u(10) // fscod, bsid, bsmod
			e.channels = ac3Channels(r.u(3), r.u(1))
		case typ == "dec3" && len(b) >= 5:
			r.u(16) // data_rate, num_ind_sub
			r.u(12) // fscod, bsid, reserved, asvc, bsmod
			e.channels = ac3Channels(r.u(3), r.u(1))
		}
		return nil
	})
}

func ac3Channels(acmod, lfe int) int {
	return []int{2, 1, 2, 3, 3, 4, 4, 5}[acmod] + lfe
}

// mp4Size is the file length the top-level boxes add up to (-1 when a box
// runs to the end of the file or the boxes cannot be followed: the first
// must be a file-level box and every type four printable characters).
func mp4Size(f *os.File) int64 {
	var pos int64
	for i := range 10000 { // fragmented files have many boxes; give up rather than read them all
		h, err := readAt(f, pos, 16)
		if err != nil {
			return -1
		}
		if len(h) < 8 {
			return pos // past the last box: the boxes end here
		}
		typ := string(h[4:8])
		if i == 0 && !slices.Contains([]string{"ftyp", "styp", "moov", "mdat", "free", "skip", "wide", "pdin"}, typ) ||
			strings.ContainsFunc(typ, func(r rune) bool { return r < 0x20 || r > 0x7e }) {
			return -1
		}
		n := int64(binary.BigEndian.Uint32(h))
		switch n {
		case 0:
			return -1
		case 1:
			if len(h) < 16 {
				return -1
			}
			n = int64(binary.BigEndian.Uint64(h[8:]))
		}
		if n < 8 {
			return -1
		}
		pos += n
	}
	return -1
}
