package audio

import (
	"bytes"
	"encoding/binary"
	"fmt"

	"github.com/AntSan813/rill/internal/audio/opus"
)

// Rill writes one unfragmented, fast-start Opus track with 20 ms packets.
// Both movie and media clocks are 48 kHz, so the edit list has no rounding.
// https://opus-codec.org/docs/opus_in_isobmff.html
type opusMP4 struct {
	Packets    [][]byte
	InputRate  int
	Channels   int
	PreSkip    int // 48 kHz samples
	Samples48k int // original PCM frames, on the same clock
}

var mp4BE = binary.BigEndian

func mp4Box(name string, parts ...[]byte) []byte {
	size := 8
	for _, part := range parts {
		size += len(part)
	}
	out := make([]byte, 8, size)
	mp4BE.PutUint32(out, uint32(size))
	copy(out[4:], name)
	for _, part := range parts {
		out = append(out, part...)
	}
	return out
}

func mp4Words(values ...int) []byte {
	out := make([]byte, 0, 4*len(values))
	for _, value := range values {
		out = mp4BE.AppendUint32(out, uint32(value))
	}
	return out
}

func mp4FullBox(name string, version int, parts ...[]byte) []byte {
	return mp4Box(name, append([][]byte{{byte(version), 0, 0, 0}}, parts...)...)
}

func mp4Matrix(out []byte) {
	mp4BE.PutUint32(out, 1<<16)
	mp4BE.PutUint32(out[16:], 1<<16)
	mp4BE.PutUint32(out[32:], 1<<30)
}

func opusMP4Header(value opusMP4) []byte {
	count := len(value.Packets)
	mediaSamples := value.Samples48k + value.PreSkip
	ftyp := mp4Box("ftyp", []byte("isom"), mp4Words(0x200), []byte("isomiso2mp41"))
	mvhd := make([]byte, 100)
	mp4BE.PutUint32(mvhd[12:], 48000)
	mp4BE.PutUint32(mvhd[16:], uint32(value.Samples48k))
	mp4BE.PutUint32(mvhd[20:], 1<<16)
	mp4BE.PutUint16(mvhd[24:], 1<<8)
	mp4Matrix(mvhd[36:])
	mp4BE.PutUint32(mvhd[96:], 2)
	tkhd := make([]byte, 84)
	tkhd[3] = 3 // enabled, in movie
	mp4BE.PutUint32(tkhd[12:], 1)
	mp4BE.PutUint32(tkhd[20:], uint32(value.Samples48k))
	mp4BE.PutUint16(tkhd[36:], 1<<8)
	mp4Matrix(tkhd[40:])
	elst := mp4FullBox("elst", 0, mp4Words(1, value.Samples48k, value.PreSkip, 1<<16))
	mdhd := make([]byte, 24)
	mp4BE.PutUint32(mdhd[12:], 48000)
	// End padding is trimmed from the final sample duration; priming is kept
	// in media time and removed by elst. mdhd - preSkip == original samples.
	mp4BE.PutUint32(mdhd[16:], uint32(mediaSamples))
	mp4BE.PutUint16(mdhd[20:], 0x55c4) // und
	hdlr := mp4FullBox("hdlr", 0, mp4Words(0), []byte("soun"), make([]byte, 12), []byte("Rill audio\x00"))
	dinf := mp4Box("dinf", mp4FullBox("dref", 0, mp4Words(1), mp4Box("url ", []byte{0, 0, 0, 1})))
	dops := []byte{0, byte(value.Channels)}
	dops = mp4BE.AppendUint16(dops, uint16(value.PreSkip))
	dops = mp4BE.AppendUint32(dops, uint32(value.InputRate))
	dops = append(dops, 0, 0, 0) // gain = 0, channel mapping family = 0
	entry := make([]byte, 28)
	mp4BE.PutUint16(entry[6:], 1) // data reference
	mp4BE.PutUint16(entry[16:], uint16(value.Channels))
	mp4BE.PutUint16(entry[18:], 16)
	mp4BE.PutUint32(entry[24:], 48000<<16)
	stsd := mp4FullBox("stsd", 0, mp4Words(1), mp4Box("Opus", entry, mp4Box("dOps", dops)))
	// All but the final packet last 960 samples; the final packet includes
	// only its valid media duration, as in ffmpeg's Opus MP4 output.
	var stts []byte
	if count == 1 {
		stts = mp4FullBox("stts", 0, mp4Words(1, 1, mediaSamples))
	} else {
		stts = mp4FullBox("stts", 0, mp4Words(2, count-1, opus.PacketSamples48k, 1, mediaSamples-(count-1)*opus.PacketSamples48k))
	}
	stsc := mp4FullBox("stsc", 0, mp4Words(1, 1, count, 1))
	sizes := mp4Words(0, count)
	for _, packet := range value.Packets {
		sizes = mp4BE.AppendUint32(sizes, uint32(len(packet)))
	}
	stsz := mp4FullBox("stsz", 0, sizes)
	// roll_distance counts MP4 samples (packets), NOT PCM samples: four
	// 20 ms packets give the required 80 ms decoder pre-roll.
	sgpd := mp4FullBox("sgpd", 1, []byte("roll"), mp4Words(2, 1), []byte{0xff, 0xfc})
	groups := mp4Words(1, min(count, 4), 0)
	if count > 4 {
		groups = mp4Words(2, 4, 0, count-4, 1)
	}
	sbgp := mp4FullBox("sbgp", 0, []byte("roll"), groups)
	moovAt := func(offset int) []byte {
		stco := mp4FullBox("stco", 0, mp4Words(1, offset))
		stbl := mp4Box("stbl", stsd, stts, stsc, stsz, stco, sgpd, sbgp)
		minf := mp4Box("minf", mp4FullBox("smhd", 0, make([]byte, 4)), dinf, stbl)
		mdia := mp4Box("mdia", mp4Box("mdhd", mdhd), hdlr, minf)
		trak := mp4Box("trak", mp4Box("tkhd", tkhd), mp4Box("edts", elst), mdia)
		return mp4Box("moov", mp4Box("mvhd", mvhd), trak)
	}
	moov := moovAt(0)
	moov = moovAt(len(ftyp) + len(moov) + 8) // one chunk, at the start of mdat
	return append(ftyp, moov...)
}

func validOpusMP4(value opusMP4) bool {
	if !opus.SupportsRate(value.InputRate) || value.Channels < 1 || value.Channels > 2 || value.PreSkip < 0 || value.PreSkip > 65535 || value.Samples48k <= 0 {
		return false
	}
	scale := 48000 / value.InputRate
	if value.PreSkip%scale != 0 || value.Samples48k%scale != 0 || value.Samples48k/scale > opus.MaxPCMBytes/(2*value.Channels) {
		return false
	}
	return len(value.Packets) == (value.Samples48k+value.PreSkip+opus.PacketSamples48k-1)/opus.PacketSamples48k
}

func muxOpusMP4(packets [][]byte, inputRate, channels, preSkip, samples48k int) ([]byte, error) {
	value := opusMP4{packets, inputRate, channels, preSkip, samples48k}
	if !validOpusMP4(value) {
		return nil, fmt.Errorf("invalid Opus MP4 parameters")
	}
	size := 0
	for _, packet := range packets {
		if opus.PacketSamples(packet) != opus.PacketSamples48k {
			return nil, fmt.Errorf("invalid Opus MP4 packet")
		}
		size += len(packet)
		if size > opus.MaxPCMBytes {
			return nil, fmt.Errorf("Opus MP4 exceeds the local size limit")
		}
	}
	out := opusMP4Header(value)
	out = append(out, mp4Words(size+8)...)
	out = append(out, "mdat"...)
	for _, packet := range packets {
		out = append(out, packet...)
	}
	return out, nil
}

type mp4Part struct {
	name  string
	data  []byte
	start int
}

// splitMP4 rejects zero/extended sizes, truncation and unbounded box lists.
func splitMP4(raw []byte) ([]mp4Part, error) {
	var parts []mp4Part
	for at := 0; at < len(raw); {
		if len(raw)-at < 8 || len(parts) >= 16 {
			return nil, fmt.Errorf("invalid MP4 boxes")
		}
		size := int64(mp4BE.Uint32(raw[at:]))
		if size < 8 || size > int64(len(raw)-at) {
			return nil, fmt.Errorf("invalid MP4 box size")
		}
		end := at + int(size)
		parts = append(parts, mp4Part{string(raw[at+4 : at+8]), raw[at+8 : end], at})
		at = end
	}
	return parts, nil
}

func mp4Child(raw []byte, path ...string) ([]byte, error) {
	for _, name := range path {
		parts, err := splitMP4(raw)
		if err != nil {
			return nil, err
		}
		var child []byte
		for _, part := range parts {
			if part.name == name {
				if child != nil {
					return nil, fmt.Errorf("duplicate MP4 %s", name)
				}
				child = part.data
			}
		}
		if child == nil {
			return nil, fmt.Errorf("missing MP4 %s", name)
		}
		raw = child
	}
	return raw, nil
}

// demuxOpusMP4 accepts exactly the layout emitted above, not arbitrary media.
// Canonical header comparison validates every table, duration, offset, channel
// mapping and edit; sizes are bounded before allocating any packet table.
func demuxOpusMP4(raw []byte) (opusMP4, error) {
	bad := func() (opusMP4, error) { return opusMP4{}, fmt.Errorf("invalid Rill Opus MP4") }
	if len(raw) < 8 || len(raw) > opus.MaxPCMBytes {
		return bad()
	}
	top, err := splitMP4(raw)
	if err != nil || len(top) != 3 || top[0].name != "ftyp" || top[1].name != "moov" || top[2].name != "mdat" {
		return bad()
	}
	moov := top[1].data
	elst, err := mp4Child(moov, "trak", "edts", "elst")
	if err != nil || len(elst) != 20 {
		return bad()
	}
	stbl, err := mp4Child(moov, "trak", "mdia", "minf", "stbl")
	if err != nil {
		return bad()
	}
	stsd, err := mp4Child(stbl, "stsd")
	if err != nil || len(stsd) < 8 {
		return bad()
	}
	entry, err := mp4Child(stsd[8:], "Opus")
	if err != nil || len(entry) < 28 {
		return bad()
	}
	dops, err := mp4Child(entry[28:], "dOps")
	if err != nil || len(dops) != 11 {
		return bad()
	}
	stsz, err := mp4Child(stbl, "stsz")
	if err != nil || len(stsz) < 12 {
		return bad()
	}
	count := int64(mp4BE.Uint32(stsz[8:]))
	if count <= 0 || count*4 != int64(len(stsz)-12) {
		return bad()
	}
	value := opusMP4{InputRate: int(mp4BE.Uint32(dops[4:])), Channels: int(dops[1]), PreSkip: int(mp4BE.Uint16(dops[2:])), Samples48k: int(mp4BE.Uint32(elst[8:]))}
	// Validate count and decoded allocation before materializing packet slices.
	if !opus.SupportsRate(value.InputRate) || count > int64(opus.MaxPCMBytes/2/(value.InputRate/50)+4) {
		return bad()
	}
	value.Packets = make([][]byte, int(count))
	if !validOpusMP4(value) {
		return bad()
	}
	mdat, at := top[2].data, 0
	for i := range value.Packets {
		size := int64(mp4BE.Uint32(stsz[12+i*4:]))
		if size <= 0 || size > opus.MaxPacketBytes || size > int64(len(mdat)-at) {
			return bad()
		}
		packet := mdat[at : at+int(size)]
		if opus.PacketSamples(packet) != opus.PacketSamples48k {
			return bad()
		}
		value.Packets[i] = packet
		at += int(size)
	}
	if at != len(mdat) || !bytes.Equal(raw[:top[2].start], opusMP4Header(value)) {
		return bad()
	}
	return value, nil
}
