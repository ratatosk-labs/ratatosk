package tracks

import (
	"errors"
	"os"
	"strings"
)

// Matroska element IDs (with their length marker, as written).
const (
	idEBML         = 0x1A45DFA3
	idSegment      = 0x18538067
	idSeekHead     = 0x114D9B74
	idSeek         = 0x4DBB
	idSeekID       = 0x53AB
	idSeekPosition = 0x53AC
	idTracks       = 0x1654AE6B
	idCluster      = 0x1F43B675
	idTrackEntry   = 0xAE
	idTrackType    = 0x83
	idLanguage     = 0x22B59C
	idLanguageIETF = 0x22B59D
	idCodecID      = 0x86
	idCodecPrivate = 0x63A2
	idVideo        = 0xE0
	idAudio        = 0xE1
	idChannels     = 0x9F
	idStereoMode   = 0x53B8
	idColour       = 0x55B0
	// Colour children
	idBitsPerChannel = 0x55B2
	idTransfer       = 0x55BA
	idPrimaries      = 0x55BB
	// Dolby Vision configuration (and other block additions)
	idBlockAdditionMapping = 0x41E4
	idBlockAddIDType       = 0x41E7
	idBlockAddIDExtraData  = 0x41ED
)

var errMKV = errors.New("mkv: no track list")

// probeMKV finds the Tracks element through the SeekHead, or by stepping over
// the segment's elements up to the first cluster, and reads only that.
func probeMKV(f *os.File) (Tracks, error) {
	fi, err := f.Stat()
	if err != nil {
		return Tracks{}, err
	}
	id, size, n, err := headerAt(f, 0)
	if err != nil || id != idEBML {
		return Tracks{}, errMKV
	}
	pos := int64(n) + size
	if id, size, n, err = headerAt(f, pos); err != nil || id != idSegment {
		return Tracks{}, errMKV
	}
	seg := pos + int64(n)
	end := fi.Size()
	if size >= 0 {
		end = min(end, seg+size)
	}
	jumped := false
	for p := seg; p < end; {
		id, size, n, err := headerAt(f, p)
		if err != nil {
			return Tracks{}, err
		}
		if id == idCluster || size < 0 {
			break
		}
		switch id {
		case idTracks:
			b, err := readAt(f, p+int64(n), min(size, 16<<20))
			if err != nil {
				return Tracks{}, err
			}
			return trackEntries(b)
		case idSeekHead:
			b, err := readAt(f, p+int64(n), min(size, 1<<20))
			if err != nil {
				return Tracks{}, err
			}
			if at, ok := seekTracks(b); ok && !jumped && seg+at != p {
				p, jumped = seg+at, true
				continue
			}
		}
		p += int64(n) + size
	}
	return Tracks{}, errMKV
}

// seekTracks returns the Tracks position (relative to the segment data) from
// a SeekHead.
func seekTracks(b []byte) (int64, bool) {
	var at int64
	found := false
	children(b, func(id uint64, d []byte) {
		if id != idSeek {
			return
		}
		var sid, pos uint64
		children(d, func(id uint64, v []byte) {
			switch id {
			case idSeekID:
				sid = beUint(v)
			case idSeekPosition:
				pos = beUint(v)
			}
		})
		if sid == idTracks && !found {
			at, found = int64(pos), true
		}
	})
	return at, found
}

// trackEntries reads the TrackEntry elements in a Tracks element's data:
// languages (a track without Language is English; LanguageIETF wins), and
// the media info of the first video track and of the audio tracks.
func trackEntries(b []byte) (Tracks, error) {
	var t Tracks
	err := children(b, func(id uint64, d []byte) {
		if id != idTrackEntry {
			return
		}
		var typ, stereo uint64
		channels := uint64(1) // Matroska default
		var codec string
		var private []byte
		lang, ietf := "eng", ""
		primaries, transfer, depth, dv := 0, 0, 0, -1
		children(d, func(id uint64, v []byte) {
			switch id {
			case idTrackType:
				typ = beUint(v)
			case idLanguage:
				lang = strings.TrimRight(string(v), "\x00")
			case idLanguageIETF:
				ietf = strings.TrimRight(string(v), "\x00")
			case idCodecID:
				codec = strings.TrimRight(string(v), "\x00")
			case idCodecPrivate:
				private = v
			case idAudio:
				children(v, func(id uint64, v []byte) {
					if id == idChannels {
						channels = beUint(v)
					}
				})
			case idVideo:
				children(v, func(id uint64, v []byte) {
					switch id {
					case idStereoMode:
						stereo = beUint(v)
					case idColour:
						children(v, func(id uint64, v []byte) {
							switch id {
							case idBitsPerChannel:
								depth = int(beUint(v))
							case idPrimaries:
								primaries = int(beUint(v))
							case idTransfer:
								transfer = int(beUint(v))
							}
						})
					}
				})
			case idBlockAdditionMapping:
				var typ uint64
				var extra []byte
				children(v, func(id uint64, v []byte) {
					switch id {
					case idBlockAddIDType:
						typ = beUint(v)
					case idBlockAddIDExtraData:
						extra = v
					}
				})
				if typ == fourcc("dvcC") || typ == fourcc("dvvC") || typ == fourcc("dvwC") {
					dv = dvCompat(extra)
				}
			}
		})
		if ietf != "" {
			lang = ietf
		}
		switch typ {
		case 1:
			if t.Video != nil {
				return
			}
			v := &Video{ThreeD: stereo > 0}
			v.Format, v.CodecID = mkvVideoFormat(codec, private)
			var d, p, tr int
			switch v.Format {
			case "hevc":
				d, p, tr = hevcConfig(private)
			case "h264":
				d = avcConfig(private)
			case "av1":
				d = av1Config(private)
			}
			v.BitDepth = cmpOr(d, depth)
			v.HDR = hdrFormat(v.BitDepth, cmpOr(primaries, p), cmpOr(transfer, tr), dv)
			t.Video = v
		case 2:
			t.add(true, Code(lang))
			t.AudioStreams = append(t.AudioStreams, audioStream(mkvAudioFormat(codec), codec, int(channels), lang))
		case 17:
			t.add(false, Code(lang))
		}
	})
	return t, err
}

// audioStream keeps the codec id of AAC and DTS (profile hints) and no
// language for an untagged track.
func audioStream(format, codecID string, channels int, lang string) AudioStream {
	a := AudioStream{Format: format, Channels: channels, Language: lang}
	if format == "aac" || format == "dts" {
		a.CodecID = codecID
	}
	if Code(lang) == "?" {
		a.Language = ""
	}
	return a
}

func fourcc(s string) uint64 { return beUint([]byte(s)) }

// mkvVideoFormat maps a Matroska codec id to ffprobe's codec name; VfW
// tracks carry a FourCC in their BITMAPINFOHEADER.
func mkvVideoFormat(codec string, private []byte) (string, string) {
	switch {
	case codec == "V_MPEG4/ISO/AVC":
		return "h264", ""
	case codec == "V_MPEGH/ISO/HEVC":
		return "hevc", ""
	case codec == "V_MPEGI/ISO/VVC":
		return "vvc", ""
	case codec == "V_AV1":
		return "av1", ""
	case codec == "V_VP9", codec == "V_VP8":
		return strings.ToLower(codec[2:]), ""
	case codec == "V_MPEG2":
		return "mpeg2video", ""
	case codec == "V_MPEG1":
		return "mpeg1video", ""
	case strings.HasPrefix(codec, "V_MPEG4/ISO/"):
		return "mpeg4", ""
	case codec == "V_MS/VFW/FOURCC" && len(private) >= 20:
		cc := string(private[16:20])
		switch strings.ToUpper(cc) {
		case "XVID", "DIVX", "DX50", "DIV3", "FMP4", "MP4V":
			return "mpeg4", cc
		case "WVC1":
			return "vc1", ""
		case "WMV3", "WMV2", "WMV1":
			return strings.ToLower(cc), ""
		case "H264", "AVC1", "X264":
			return "h264", ""
		}
	}
	return "", ""
}

// mkvAudioFormat maps a Matroska codec id to ffprobe's codec name.
func mkvAudioFormat(codec string) string {
	switch {
	case strings.HasPrefix(codec, "A_AAC"):
		return "aac"
	case strings.HasPrefix(codec, "A_AC3"):
		return "ac3"
	case codec == "A_EAC3":
		return "eac3"
	case codec == "A_TRUEHD":
		return "truehd"
	case strings.HasPrefix(codec, "A_DTS"):
		return "dts"
	case codec == "A_FLAC":
		return "flac"
	case codec == "A_OPUS":
		return "opus"
	case codec == "A_VORBIS":
		return "vorbis"
	case codec == "A_MPEG/L3":
		return "mp3"
	case codec == "A_MPEG/L2":
		return "mp2"
	case strings.HasPrefix(codec, "A_PCM"):
		return "pcm_s16le"
	}
	return strings.ToLower(strings.TrimPrefix(codec, "A_"))
}

// children calls fn for each element in b, skipping any it does not know.
func children(b []byte, fn func(id uint64, data []byte)) error {
	for len(b) > 0 {
		id, size, n, ok := header(b)
		if !ok || size < 0 || int64(len(b)-n) < size {
			return errors.New("mkv: bad element")
		}
		fn(id, b[n:n+int(size)])
		b = b[n+int(size):]
	}
	return nil
}

func headerAt(f *os.File, off int64) (uint64, int64, int, error) {
	b, err := readAt(f, off, 12)
	if err != nil {
		return 0, 0, 0, err
	}
	id, size, n, ok := header(b)
	if !ok {
		return 0, 0, 0, errMKV
	}
	return id, size, n, nil
}

// header reads an element ID and data size (-1 when unknown) and returns
// the header length.
func header(b []byte) (id uint64, size int64, n int, ok bool) {
	id, k, ok := vint(b, true)
	if !ok || k > 4 {
		return 0, 0, 0, false
	}
	s, l, ok := vint(b[k:], false)
	if !ok {
		return 0, 0, 0, false
	}
	size = int64(s)
	if s == 1<<(7*l)-1 {
		size = -1
	}
	return id, size, k + l, true
}

func vint(b []byte, marker bool) (uint64, int, bool) {
	if len(b) == 0 || b[0] == 0 {
		return 0, 0, false
	}
	l := 1
	for m := byte(0x80); b[0]&m == 0; m >>= 1 {
		l++
	}
	if len(b) < l {
		return 0, 0, false
	}
	v := uint64(b[0])
	if !marker {
		v &= 0xFF >> l
	}
	for _, c := range b[1:l] {
		v = v<<8 | uint64(c)
	}
	return v, l, true
}

func beUint(b []byte) uint64 {
	var v uint64
	for _, c := range b {
		v = v<<8 | uint64(c)
	}
	return v
}

// mkvSize is the file length the Segment declares (-1 when its size is
// unknown, as live-muxed files leave it).
func mkvSize(f *os.File) int64 {
	id, size, n, err := headerAt(f, 0)
	if err != nil || id != idEBML || size < 0 {
		return -1
	}
	pos := int64(n) + size
	if id, size, n, err = headerAt(f, pos); err != nil || id != idSegment || size < 0 {
		return -1
	}
	return pos + int64(n) + size
}
