package tracks

import (
	"reflect"
	"testing"
)

func TestProbeMediaInfo(t *testing.T) {
	for _, c := range []struct {
		file  string
		video Video
		audio []AudioStream
	}{
		// HDR10 known from the SPS in the codec config (mkvmerge writes no Colour element)
		{"testdata/hdr10.mkv", Video{Format: "hevc", BitDepth: 10, HDR: "HDR10"},
			[]AudioStream{{Format: "eac3", Channels: 6, Language: "en"}, {Format: "aac", CodecID: "A_AAC", Channels: 2, Language: "ja"}}},
		{"testdata/hdr10.mp4", Video{Format: "hevc", BitDepth: 10, HDR: "HDR10"},
			[]AudioStream{{Format: "eac3", Channels: 6, Language: "eng"}, {Format: "aac", Channels: 2, Language: "jpn"}}},
		{"testdata/tracks.mkv", Video{Format: "h264", BitDepth: 8},
			[]AudioStream{{Format: "opus", Channels: 1, Language: "jpn"}, {Format: "opus", Channels: 1, Language: "eng"}}},
		{"testdata/tracks.mp4", Video{Format: "h264", BitDepth: 8},
			[]AudioStream{{Format: "aac", Channels: 1, Language: "jpn"}, {Format: "aac", Channels: 1, Language: "spa"}}},
	} {
		got, err := Probe(c.file)
		if err != nil {
			t.Fatal(c.file, err)
		}
		if got.Video == nil || *got.Video != c.video {
			t.Errorf("%s video: got %+v, want %+v", c.file, got.Video, c.video)
		}
		if !reflect.DeepEqual(got.AudioStreams, c.audio) {
			t.Errorf("%s audio: got %+v, want %+v", c.file, got.AudioStreams, c.audio)
		}
	}
}

// Dolby Vision comes from the dvcC/dvvC block addition mapping; its base
// layer compatibility id says what else the video is.
func TestMKVDolbyVision(t *testing.T) {
	hvcC := make([]byte, 23)
	hvcC[0], hvcC[17] = 1, 0xF8|2 // bitDepthLumaMinus8 = 2
	for compat, want := range map[byte]string{1: "DV HDR10", 2: "DV SDR", 4: "DV HLG", 6: "DV HDR10", 0: "DV"} {
		dv := []byte{1, 0, 0x10, 0x35, compat << 4, 0, 0, 0}
		entry := ebml([]byte{0xAE},
			ebml([]byte{0x83}, []byte{1}),
			ebml([]byte{0x86}, []byte("V_MPEGH/ISO/HEVC")),
			ebml([]byte{0x63, 0xA2}, hvcC),
			ebml([]byte{0x41, 0xE4}, ebml([]byte{0x41, 0xE7}, []byte("dvvC")), ebml([]byte{0x41, 0xED}, dv)))
		got, err := trackEntries(entry)
		if err != nil {
			t.Fatal(err)
		}
		if got.Video == nil || got.Video.HDR != want || got.Video.BitDepth != 10 {
			t.Errorf("compat %d: got %+v, want %s", compat, got.Video, want)
		}
	}
}

func TestFormat(t *testing.T) {
	a := func(format, id string, ch int) Tracks {
		return Tracks{AudioStreams: []AudioStream{{Format: format, CodecID: id, Channels: ch}}}
	}
	for _, c := range []struct {
		t     Tracks
		scene string
		codec string
	}{
		{a("truehd", "", 8), "Movie.2019.2160p.UHD.BluRay.REMUX.TrueHD.Atmos.7.1-GRP", "TrueHD Atmos"},
		{a("truehd", "", 8), "Movie.2019.1080p.BluRay.REMUX.TrueHD.7.1-GRP", "TrueHD"},
		{a("dts", "", 6), "Movie.2019.1080p.BluRay.DTS-HD.MA.5.1-GRP", "DTS-HD MA"},
		{a("dts", "A_DTS/LOSSLESS", 6), "Movie", "DTS-HD MA"},
		{a("dts", "", 8), "Movie.2019.2160p.BluRay.REMUX.DTS-X.7.1-GRP", "DTS-X"},
		{a("dts", "", 6), "Movie.2019.1080p.BluRay.DTS.5.1-GRP", "DTS"},
		{a("eac3", "", 6), "Show.S01E01.1080p.WEB-DL.DDP5.1.Atmos.H.264-GRP", "EAC3 Atmos"},
		{a("eac3", "", 6), "Show.S01E01.1080p.WEB-DL.DDP5.1.H.264-GRP", "EAC3"},
		{a("aac", "A_AAC/MPEG4/LC/SBR", 2), "", "HE-AAC"},
		{a("aac", "A_AAC", 2), "", "AAC"},
		{a("flac", "", 2), "", "FLAC"},
		{a("pcm_s16le", "", 2), "", "PCM"},
		{Tracks{}, "", ""},
	} {
		if got := c.t.AudioCodec(c.scene); got != c.codec {
			t.Errorf("AudioCodec(%+v, %q) = %q, want %q", c.t.AudioStreams, c.scene, got, c.codec)
		}
	}
	for ch, want := range map[int]string{0: "", 1: "1.0", 2: "2.0", 6: "5.1", 7: "6.1", 8: "7.1"} {
		if got := a("ac3", "", ch).AudioChannels(); got != want {
			t.Errorf("AudioChannels(%d) = %q, want %q", ch, got, want)
		}
	}
	v := func(format string, depth int, hdr string) Tracks {
		return Tracks{Video: &Video{Format: format, BitDepth: depth, HDR: hdr}}
	}
	for _, c := range []struct {
		t                 Tracks
		scene             string
		codec, depth, hdr string
	}{
		{v("h264", 8, ""), "Show.S01E01.1080p.WEB-DL.DDP5.1.x264-GRP", "x264", "8", ""},
		{v("h264", 8, ""), "Movie.2019.1080p.BluRay.REMUX.AVC.DTS-HD.MA.5.1-GRP", "AVC", "8", ""},
		{v("h264", 8, ""), "Show.S01E01.1080p.WEB-DL.DDP5.1.H.264-GRP", "h264", "8", ""},
		{v("hevc", 10, "HDR10"), "Show.S01E01.2160p.WEB-DL.DDP5.1.HDR10+.H.265-GRP", "h265", "10", "HDR10Plus"},
		{v("hevc", 10, "DV HDR10"), "Show.S01E01.2160p.WEB-DL.DV.HDR10Plus.x265-GRP", "x265", "10", "DV HDR10Plus"},
		{v("hevc", 10, "HDR10"), "Movie.2019.2160p.UHD.BluRay.REMUX.HDR.HEVC-GRP", "HEVC", "10", "HDR10"},
		{v("av1", 10, "HLG"), "", "AV1", "10", "HLG"},
		{v("hevc", 0, ""), "", "h265", "8", ""},
		{Tracks{}, "x264", "", "", ""},
	} {
		if got := c.t.VideoCodec(c.scene); got != c.codec {
			t.Errorf("VideoCodec(%+v, %q) = %q, want %q", c.t.Video, c.scene, got, c.codec)
		}
		if got := c.t.VideoBitDepth(); got != c.depth {
			t.Errorf("VideoBitDepth(%+v) = %q, want %q", c.t.Video, got, c.depth)
		}
		if got := c.t.DynamicRangeType(c.scene); got != c.hdr {
			t.Errorf("DynamicRangeType(%+v, %q) = %q, want %q", c.t.Video, c.scene, got, c.hdr)
		}
	}
	langs := func(l ...string) Tracks {
		var t Tracks
		for _, x := range l {
			t.AudioStreams = append(t.AudioStreams, AudioStream{Format: "aac", Language: x})
		}
		return t
	}
	for _, c := range []struct {
		t    Tracks
		want string
	}{
		{langs("jpn", "eng"), "[JA+EN]"}, {langs("eng"), ""}, {langs("eng", "eng"), ""}, {langs("und"), ""},
		{langs("ger", "en-US"), "[DE+EN]"}, {langs("", "jpn"), "[JA]"},
	} {
		if got := c.t.AudioLanguages(); got != c.want {
			t.Errorf("AudioLanguages(%+v) = %q, want %q", c.t.AudioStreams, got, c.want)
		}
	}
}
