package tracks

import "slices"

// Codec configuration records (Matroska CodecPrivate, MP4 sample entry
// boxes): bit depth, and the colour description of HEVC from its SPS, which
// mkvmerge does not copy into a Matroska Colour element.

// hevcConfig reads an HEVCDecoderConfigurationRecord (hvcC).
func hevcConfig(b []byte) (depth, primaries, transfer int) {
	if len(b) < 23 {
		return 0, 0, 0
	}
	depth = int(b[17]&7) + 8
	pos := 23
	for range int(b[22]) {
		if pos+3 > len(b) {
			break
		}
		typ, n := b[pos]&0x3f, int(b[pos+1])<<8|int(b[pos+2])
		pos += 3
		for range n {
			if pos+2 > len(b) {
				return
			}
			l := int(b[pos])<<8 | int(b[pos+1])
			pos += 2
			if pos+l > len(b) {
				return
			}
			if typ == 33 && primaries == 0 {
				primaries, transfer = hevcSPSColour(b[pos : pos+l])
			}
			pos += l
		}
	}
	return depth, primaries, transfer
}

// avcConfig returns the bit depth from an AVCDecoderConfigurationRecord
// (avcC); only high profiles carry it, others are 8 bit.
func avcConfig(b []byte) int {
	if len(b) < 7 {
		return 0
	}
	pos := 6
	skip := func(n int) bool { // n parameter sets with 16-bit lengths
		for range n {
			if pos+2 > len(b) {
				return false
			}
			pos += 2 + (int(b[pos])<<8 | int(b[pos+1]))
		}
		return pos < len(b)
	}
	if !skip(int(b[5] & 0x1f)) {
		return 8
	}
	n := int(b[pos])
	pos++
	if !skip(n) || pos+2 > len(b) || !slices.Contains([]byte{100, 110, 122, 144, 244, 44, 83, 86, 118, 128, 134, 135, 138, 139}, b[1]) {
		return 8
	}
	return int(b[pos+1]&7) + 8
}

// av1Config returns the bit depth from an AV1CodecConfigurationRecord.
func av1Config(b []byte) int {
	if len(b) < 3 {
		return 0
	}
	switch {
	case b[2]&0x40 == 0:
		return 8
	case b[2]&0x20 != 0:
		return 12
	}
	return 10
}

// hdrFormat is Sonarr's VideoFileInfoReader.GetHdrFormat with what headers
// hold: dv is the Dolby Vision base layer compatibility id (-1 without Dolby
// Vision). PQ counts as HDR10: mastering metadata is usually in the frames.
func hdrFormat(depth, primaries, transfer, dv int) string {
	if depth < 10 {
		return ""
	}
	if dv >= 0 {
		switch dv {
		case 1, 6:
			return "DV HDR10"
		case 2:
			return "DV SDR"
		case 4:
			return "DV HLG"
		}
		return "DV"
	}
	if primaries != 9 {
		return ""
	}
	switch transfer {
	case 16:
		return "HDR10"
	case 18:
		return "HLG"
	}
	return ""
}

// dvCompat reads the base layer signal compatibility id of a Dolby Vision
// configuration record (dvcC/dvvC/dvwC).
func dvCompat(b []byte) int {
	if len(b) < 5 {
		return 0
	}
	return int(b[4] >> 4)
}

type bitReader struct {
	b   []byte
	pos int // in bits
}

func (r *bitReader) u(n int) int {
	v := 0
	for range n {
		i := r.pos / 8
		bit := 0
		if i < len(r.b) {
			bit = int(r.b[i]>>(7-r.pos%8)) & 1
		}
		v = v<<1 | bit
		r.pos++
	}
	return v
}

func (r *bitReader) ue() int {
	zeros := 0
	for r.u(1) == 0 && zeros < 32 {
		zeros++
	}
	return 1<<zeros - 1 + r.u(zeros)
}

func (r *bitReader) se() { r.ue() }

func (r *bitReader) over() bool { return r.pos > len(r.b)*8 }

// hevcSPSColour walks an HEVC SPS NAL unit (H.265 7.3.2.2) to the VUI
// colour description; 0, 0 when it has none.
func hevcSPSColour(nal []byte) (primaries, transfer int) {
	var rbsp []byte // without emulation prevention bytes
	for i := 2; i < len(nal); i++ {
		if nal[i] == 3 && len(rbsp) >= 2 && rbsp[len(rbsp)-1] == 0 && rbsp[len(rbsp)-2] == 0 {
			continue
		}
		rbsp = append(rbsp, nal[i])
	}
	r := &bitReader{b: rbsp}
	r.u(4)
	subLayers := r.u(3)
	r.u(1)
	r.u(96) // general profile, tier and level
	profile, level := make([]bool, subLayers), make([]bool, subLayers)
	for i := range subLayers {
		profile[i], level[i] = r.u(1) == 1, r.u(1) == 1
	}
	if subLayers > 0 {
		r.u(2 * (8 - subLayers))
	}
	for i := range subLayers {
		if profile[i] {
			r.u(88)
		}
		if level[i] {
			r.u(8)
		}
	}
	r.ue()
	if r.ue() == 3 {
		r.u(1)
	}
	r.ue()
	r.ue()
	if r.u(1) == 1 {
		r.ue()
		r.ue()
		r.ue()
		r.ue()
	}
	r.ue()
	r.ue()
	pocBits := r.ue() + 4
	start := subLayers
	if r.u(1) == 1 {
		start = 0
	}
	for i := start; i <= subLayers; i++ {
		r.ue()
		r.ue()
		r.ue()
	}
	for range 6 {
		r.ue()
	}
	if scalingList := r.u(1) == 1; scalingList && r.u(1) == 1 { // enabled, then data present
		for size := range 4 {
			step := 1
			if size == 3 {
				step = 3
			}
			for m := 0; m < 6; m += step {
				if r.u(1) == 0 {
					r.ue()
					continue
				}
				if size > 1 {
					r.se()
				}
				for range min(64, 1<<(4+size<<1)) {
					r.se()
				}
			}
		}
	}
	r.u(1)
	r.u(1)
	if r.u(1) == 1 {
		r.u(8)
		r.ue()
		r.ue()
		r.u(1)
	}
	sets := r.ue()
	deltas := make([]int, sets)
	for i := range sets {
		if r.over() || sets > 64 {
			return 0, 0
		}
		if i != 0 && r.u(1) == 1 { // predicted from the previous set
			r.u(1)
			r.ue()
			n := 0
			for range deltas[i-1] + 1 {
				used := r.u(1) == 1
				if used || r.u(1) == 1 {
					n++
				}
			}
			deltas[i] = n
			continue
		}
		neg, pos := r.ue(), r.ue()
		if neg > 16 || pos > 16 {
			return 0, 0
		}
		for range neg + pos {
			r.ue()
			r.u(1)
		}
		deltas[i] = neg + pos
	}
	if r.u(1) == 1 {
		n := r.ue()
		if n > 32 {
			return 0, 0
		}
		for range n {
			r.u(pocBits)
			r.u(1)
		}
	}
	r.u(1)
	r.u(1)
	if r.u(1) == 0 { // no VUI
		return 0, 0
	}
	if r.u(1) == 1 && r.u(8) == 255 {
		r.u(32)
	}
	if r.u(1) == 1 {
		r.u(1)
	}
	if r.u(1) == 0 {
		return 0, 0
	}
	r.u(4)
	if r.u(1) == 0 {
		return 0, 0
	}
	primaries, transfer = r.u(8), r.u(8)
	if r.over() {
		return 0, 0
	}
	return primaries, transfer
}
