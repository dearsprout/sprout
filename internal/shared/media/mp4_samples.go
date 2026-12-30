package media

import (
	"encoding/binary"
	"math/bits"
	"sort"
)

type mp4Extent struct {
	start uint64
	end   uint64
}

// The top-level mdat regions are visited in file order and never overlap.
func inMP4Media(regions []mp4Extent, start, size uint64) bool {
	i := sort.Search(len(regions), func(i int) bool { return regions[i].end > start })
	return i < len(regions) && start >= regions[i].start && size <= regions[i].end-start
}

func mp4VideoSamples(stbl []byte, mediaData []mp4Extent) (populated, valid bool) {
	var table mp4SampleTable
	ok := walkMP4(stbl, func(kind string, body []byte) bool {
		switch kind {
		case "stsd":
			table.descriptions = mp4VideoDescriptions(body)
			return table.descriptions > 0
		case "stsz", "stz2":
			if table.sizes.data != nil {
				return false
			}
			table.sizes = mp4Sizes(kind, body)
			return table.sizes.data != nil
		case "stsc":
			table.chunkMap = mp4Entries(body, 12)
			return table.chunkMap != nil
		case "stco", "co64":
			if table.offsets != nil {
				return false
			}
			table.offsetWidth = 4
			if kind == "co64" {
				table.offsetWidth = 8
			}
			table.offsets = mp4Entries(body, table.offsetWidth)
			return table.offsets != nil
		}
		return true
	})
	if !ok || table.descriptions == 0 || table.sizes.data == nil {
		return false, false
	}
	if table.sizes.count == 0 {
		// A fragmented file declares the description here and the samples in moof.
		return false, len(table.offsets) == 0 && len(table.chunkMap) == 0
	}
	return table.checkChunks(mediaData)
}

func mp4VideoDescriptions(body []byte) uint32 {
	if len(body) < 8 {
		return 0
	}
	count := binary.BigEndian.Uint32(body[4:8])
	var entries uint32
	ok := walkMP4(body[8:], func(_ string, sample []byte) bool {
		entries++
		return len(sample) >= 78 &&
			binary.BigEndian.Uint16(sample[6:8]) > 0 &&
			binary.BigEndian.Uint16(sample[24:26]) > 0 &&
			binary.BigEndian.Uint16(sample[26:28]) > 0
	})
	if !ok || entries != count {
		return 0
	}
	return count
}

func mp4Entries(body []byte, stride int) []byte {
	if len(body) < 8 {
		return nil
	}
	count := uint64(binary.BigEndian.Uint32(body[4:8]))
	if count*uint64(stride) != uint64(len(body)-8) {
		return nil
	}
	return body[8:]
}

type mp4SampleSizes struct {
	count uint32
	bits  int
	fixed uint32
	data  []byte
}

func mp4Sizes(kind string, body []byte) mp4SampleSizes {
	if len(body) < 12 {
		return mp4SampleSizes{}
	}
	sizes := mp4SampleSizes{count: binary.BigEndian.Uint32(body[8:12]), bits: 32, data: body[12:]}
	if sizes.count > MaxVideoBytes {
		return mp4SampleSizes{}
	}
	switch kind {
	case "stz2":
		sizes.bits = int(body[7])
		if sizes.bits != 4 && sizes.bits != 8 && sizes.bits != 16 {
			return mp4SampleSizes{}
		}
	case "stsz":
		sizes.fixed = binary.BigEndian.Uint32(body[4:8])
		if sizes.fixed != 0 {
			sizes.bits = 0
		}
	}
	if (uint64(sizes.count)*uint64(sizes.bits)+7)/8 != uint64(len(sizes.data)) {
		return mp4SampleSizes{}
	}
	return sizes
}

func (s mp4SampleSizes) sizeAt(index uint32) uint32 {
	switch s.bits {
	case 4:
		value := s.data[index/2]
		if index%2 == 0 {
			return uint32(value >> 4)
		}
		return uint32(value & 0xf)
	case 8:
		return uint32(s.data[index])
	case 16:
		return uint32(binary.BigEndian.Uint16(s.data[index*2:]))
	case 32:
		return binary.BigEndian.Uint32(s.data[index*4:])
	default:
		return s.fixed
	}
}

type mp4SampleTable struct {
	descriptions uint32
	sizes        mp4SampleSizes
	chunkMap     []byte
	offsets      []byte
	offsetWidth  int
}

func (t mp4SampleTable) checkChunks(mediaData []mp4Extent) (populated, valid bool) {
	if len(t.offsets) == 0 || len(t.chunkMap) == 0 || binary.BigEndian.Uint32(t.chunkMap) != 1 {
		return false, false
	}

	var sample, samplesPerChunk uint32
	mapping := t.chunkMap
	for i, chunk := 0, uint32(1); i < len(t.offsets); i, chunk = i+t.offsetWidth, chunk+1 {
		if len(mapping) > 0 {
			first := binary.BigEndian.Uint32(mapping)
			if first < chunk {
				return false, false
			}
			if first == chunk {
				samplesPerChunk = binary.BigEndian.Uint32(mapping[4:8])
				description := binary.BigEndian.Uint32(mapping[8:12])
				if description == 0 || description > t.descriptions || samplesPerChunk == 0 {
					return false, false
				}
				mapping = mapping[12:]
			}
		}
		if samplesPerChunk > t.sizes.count-sample {
			return false, false
		}
		var length uint64
		for end := sample + samplesPerChunk; sample < end; sample++ {
			length += uint64(t.sizes.sizeAt(sample))
		}
		if length == 0 {
			continue
		}
		offset := uint64(binary.BigEndian.Uint32(t.offsets[i:]))
		if t.offsetWidth == 8 {
			offset = binary.BigEndian.Uint64(t.offsets[i:])
		}
		if !inMP4Media(mediaData, offset, length) {
			return false, false
		}
		populated = true
	}
	return populated, sample == t.sizes.count && len(mapping) == 0
}

func mp4VideoFragment(traf []byte, tracks map[uint32][]byte, defaults map[uint32]uint32, mediaData []mp4Extent, base uint64) uint32 {
	var track, defaultSize uint32
	var tfhd bool
	next := int64(-1)
	var samples bool
	ok := walkMP4(traf, func(kind string, body []byte) bool {
		switch kind {
		case "tfhd":
			if tfhd || len(body) < 8 {
				return false
			}
			tfhd = true
			track = binary.BigEndian.Uint32(body[4:8])
			defaultSize = defaults[track]
			flags := binary.BigEndian.Uint32(body[:4])
			i := 8
			if flags&1 != 0 { // base_data_offset_present
				if len(body) < i+8 {
					return false
				}
				base = binary.BigEndian.Uint64(body[i:])
				i += 8
			}
			i += bits.OnesCount32(flags&6) * 4 // sample description and duration
			if flags&0x10 != 0 {               // default_sample_size_present
				if len(body) < i+4 {
					return false
				}
				defaultSize = binary.BigEndian.Uint32(body[i:])
			}
			if base > MaxVideoBytes {
				return false
			}
			next = int64(base)
		case "trun":
			if !tfhd || tracks[track] == nil {
				return false
			}
			start, length, valid := mp4FragmentRun(body, base, next, defaultSize)
			if !valid || !inMP4Media(mediaData, start, length) {
				return false
			}
			next = int64(start + length)
			samples = samples || length > 0
		}
		return true
	})
	if ok && samples {
		return track
	}
	return 0
}

func mp4FragmentRun(body []byte, base uint64, next int64, defaultSize uint32) (start, length uint64, valid bool) {
	if len(body) < 8 || base > MaxVideoBytes {
		return 0, 0, false
	}
	flags := binary.BigEndian.Uint32(body[:4])
	count := binary.BigEndian.Uint32(body[4:8])
	header := 8 + bits.OnesCount32(flags&0x5)*4
	stride := bits.OnesCount32(flags&0xf00) * 4
	if count > MaxVideoBytes || uint64(header)+uint64(count)*uint64(stride) != uint64(len(body)) {
		return 0, 0, false
	}
	if flags&1 != 0 { // data_offset_present
		next = int64(base) + int64(int32(binary.BigEndian.Uint32(body[8:12])))
	}
	if next < 0 {
		return 0, 0, false
	}
	if flags&0x200 == 0 { // sample_size_present
		return uint64(next), uint64(count) * uint64(defaultSize), count == 0 || defaultSize > 0
	}
	sizeOffset := header
	if flags&0x100 != 0 { // sample_duration_present precedes size
		sizeOffset += 4
	}
	for i := uint32(0); i < count; i++ {
		length += uint64(binary.BigEndian.Uint32(body[sizeOffset:]))
		sizeOffset += stride
	}
	return uint64(next), length, true
}
