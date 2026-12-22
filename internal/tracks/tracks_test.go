package tracks

import (
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
)

func TestProbe(t *testing.T) {
	for _, c := range []struct {
		file string
		want Tracks
	}{
		{"testdata/tracks.mkv", Tracks{Audio: []string{"ja", "en"}, Subs: []string{"en", "no", "?"}}},
		// mkvmerge: no Language element for English, BCP 47 tags, a hearing impaired flag
		{"testdata/mkvmerge.mkv", Tracks{Audio: []string{"ja", "en"}, Subs: []string{"en", "no", "?"}}},
		{"testdata/tracks.mp4", Tracks{Audio: []string{"ja", "es"}, Subs: []string{"en"}}}, // moov after mdat
	} {
		got, err := Probe(c.file)
		if err != nil {
			t.Fatal(c.file, err)
		}
		if got := (Tracks{Audio: got.Audio, Subs: got.Subs}); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %+v, want %+v", c.file, got, c.want)
		}
	}
	if _, err := Probe("testdata/movie.avi"); !errors.Is(err, ErrUnsupported) {
		t.Errorf("avi: %v", err)
	}
	// The content picks the reader: an MPEG-TS named .mp4 plays, so it is not read (no problem);
	// a Matroska file named .mp4 is read as Matroska; junk is still a problem.
	dir := t.TempDir()
	ts := make([]byte, 188*3)
	for i := 0; i < len(ts); i += 188 {
		ts[i] = 0x47
	}
	mkv, _ := os.ReadFile("testdata/tracks.mkv")
	for name, b := range map[string][]byte{"ts.mp4": ts, "mkv.mp4": mkv, "junk.mp4": []byte("not a video at all")} {
		os.WriteFile(filepath.Join(dir, name), b, 0o644)
	}
	if _, err := Probe(filepath.Join(dir, "ts.mp4")); !errors.Is(err, ErrUnsupported) {
		t.Errorf("MPEG-TS as .mp4: %v", err)
	}
	if got, err := Probe(filepath.Join(dir, "mkv.mp4")); err != nil || !reflect.DeepEqual(got.Audio, []string{"ja", "en"}) {
		t.Errorf("Matroska as .mp4: %v %v", got.Audio, err)
	}
	if _, err := Probe(filepath.Join(dir, "junk.mp4")); err == nil || errors.Is(err, ErrUnsupported) {
		t.Errorf("junk .mp4: %v", err)
	}
}

// ebml encodes an element with a one or two byte size.
func ebml(id []byte, data ...[]byte) []byte {
	var body []byte
	for _, d := range data {
		body = append(body, d...)
	}
	out := append([]byte{}, id...)
	if len(body) < 127 {
		return append(append(out, 0x80|byte(len(body))), body...)
	}
	return append(append(out, 0x40|byte(len(body)>>8), byte(len(body))), body...)
}

// Elements the reader does not know are skipped; a track without a Language
// element is English; a BCP 47 tag wins over the legacy code.
func TestMKVTrackEntries(t *testing.T) {
	typ := func(n byte) []byte { return ebml([]byte{0x83}, []byte{n}) }
	lang := func(s string) []byte { return ebml([]byte{0x22, 0xB5, 0x9C}, []byte(s)) }
	ietf := func(s string) []byte { return ebml([]byte{0x22, 0xB5, 0x9D}, []byte(s)) }
	entry := func(data ...[]byte) []byte { return ebml([]byte{0xAE}, data...) }
	tracks := append(append(append(
		entry(typ(2), ebml([]byte{0x55, 0xAB}, []byte{1}), ebml([]byte{0x63, 0xA2}, make([]byte, 300))),
		entry(typ(17), lang("por"), ietf("pt-BR"))...),
		entry(typ(1), lang("fre"))...),
		entry(ebml([]byte{0xE0}, typ(1)), typ(17), lang("jpn"))...) // TrackType inside Video is not the track's
	got, err := trackEntries(tracks)
	if err != nil {
		t.Fatal(err)
	}
	if want := (Tracks{Audio: []string{"en"}, Subs: []string{"pt", "ja"}}); !reflect.DeepEqual(Tracks{Audio: got.Audio, Subs: got.Subs}, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}
func TestSidecars(t *testing.T) {
	video := "Show - S01E01 - Pilot [WEBDL-1080p]-PSA.mkv"
	names := []string{
		video,
		"Show - S01E01 - Pilot [WEBDL-1080p]-PSA.en.srt",
		"Show - S01E01 - Pilot [WEBDL-1080p]-PSA.eng.sdh.srt",
		"Show - S01E01 - Pilot [WEBDL-1080p]-PSA.3.zh.srt",
		"Show - S01E01 - Pilot [WEBDL-1080p]-PSA.pt-BR.forced.ass",
		"Show - S01E01 - Pilot [WEBDL-1080p]-PSA.hi.srt", // hearing impaired, no language
		"Show - S01E01 - Pilot [WEBDL-1080p]-PSA.nfo",
		"Show - S01E02 - Next [WEBDL-1080p]-PSA.ja.srt",
	}
	want := []string{"en", "zh", "pt", "?"}
	if got := Sidecars(video, names); !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	if got := Sidecars("a.mkv", []string{"a.mkv"}); got != nil {
		t.Errorf("no sidecars: %v", got)
	}
}

func TestCode(t *testing.T) {
	for in, want := range map[string]string{
		"jpn": "ja", "eng": "en", "ENG": "en", "en-US": "en", "pt_BR": "pt", "ger": "de", "deu": "de",
		"nor": "no", "nob": "no", "nno": "no", "chi": "zh", "und": "?", "": "?", "zz9": "?", "mul": "?",
	} {
		if got := Code(in); got != want {
			t.Errorf("Code(%q) = %q, want %q", in, got, want)
		}
	}
}

// A last top-level box longer than the file (a cut-off mdat) still lets
// moov be read, and the file is reported as cut off.
func TestMP4CutOff(t *testing.T) {
	b, _ := os.ReadFile("testdata/tracks.mp4")
	box := func(at int) []byte { return b[at : at+int(binary.BigEndian.Uint32(b[at:]))] }
	mdat := append([]byte{}, box(40)...)
	binary.BigEndian.PutUint32(mdat, uint32(len(mdat)+1000))
	file := filepath.Join(t.TempDir(), "cut.mp4")
	os.WriteFile(file, slices.Concat(box(0), box(744), mdat), 0o644)
	got, err := Probe(file)
	if !errors.Is(err, ErrTruncated) || !slices.Equal(got.Audio, []string{"ja", "es"}) {
		t.Errorf("got %+v, %v", got, err)
	}
}

// A file shorter than its container says (an incomplete download or copy) is
// reported, with the tracks still read when they come before the cut; a whole
// file is not.
func TestTruncated(t *testing.T) {
	for _, name := range []string{"tracks.mkv", "mkvmerge.mkv", "hdr10.mkv", "tracks.mp4", "hdr10.mp4"} {
		path := filepath.Join("testdata", name)
		whole, err := Probe(path)
		if err != nil {
			t.Fatal(name, err)
		}
		b, _ := os.ReadFile(path)
		cut := filepath.Join(t.TempDir(), name)
		os.WriteFile(cut, b[:len(b)-10], 0o644)
		got, err := Probe(cut)
		if !errors.Is(err, ErrTruncated) {
			t.Errorf("%s cut: %v", name, err)
		}
		if filepath.Ext(name) == ".mkv" && !reflect.DeepEqual(got.Audio, whole.Audio) {
			t.Errorf("%s cut: audio %v, want %v", name, got.Audio, whole.Audio)
		}
	}
}
