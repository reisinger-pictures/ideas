package media

import (
	"bytes"
	"encoding/binary"
	"strings"
)

// exifOrientation returns the EXIF orientation (1..8) of a JPEG or 0 when the
// file carries none. Every offset is bounds-checked: a corrupt file must never
// crash or allocate from attacker-controlled lengths.
func exifOrientation(data []byte) int {
	payload := exifPayload(data)
	if payload == nil {
		return 0
	}
	return tiffOrientation(payload)
}

// exifPayload finds the APP1 "Exif" segment of a JPEG and returns the TIFF
// block after the Exif header.
func exifPayload(data []byte) []byte {
	if len(data) < 4 || data[0] != 0xff || data[1] != 0xd8 {
		return nil
	}
	pos := 2
	for pos+4 <= len(data) {
		if data[pos] != 0xff {
			return nil
		}
		marker := data[pos+1]
		switch {
		case marker == 0xd8 || marker == 0x01 || (marker >= 0xd0 && marker <= 0xd7):
			pos += 2
			continue
		case marker == 0xda || marker == 0xd9:
			return nil
		}
		segLen := int(binary.BigEndian.Uint16(data[pos+2 : pos+4]))
		if segLen < 2 || pos+2+segLen > len(data) {
			return nil
		}
		payload := data[pos+4 : pos+2+segLen]
		if marker == 0xe1 && bytes.HasPrefix(payload, []byte("Exif\x00\x00")) {
			return payload[6:]
		}
		pos += 2 + segLen
	}
	return nil
}

// tiffOrientation reads tag 0x0112 from the first IFD of a TIFF block.
func tiffOrientation(t []byte) int {
	if len(t) < 8 {
		return 0
	}
	var order binary.ByteOrder
	switch {
	case t[0] == 'I' && t[1] == 'I':
		order = binary.LittleEndian
	case t[0] == 'M' && t[1] == 'M':
		order = binary.BigEndian
	default:
		return 0
	}
	if order.Uint16(t[2:4]) != 42 {
		return 0
	}
	ifdOffset := int(order.Uint32(t[4:8]))
	if ifdOffset < 8 || ifdOffset+2 > len(t) {
		return 0
	}
	count := int(order.Uint16(t[ifdOffset : ifdOffset+2]))
	entry := ifdOffset + 2
	for i := 0; i < count; i++ {
		if entry+12 > len(t) {
			return 0
		}
		tag := order.Uint16(t[entry : entry+2])
		typ := order.Uint16(t[entry+2 : entry+4])
		n := order.Uint32(t[entry+4 : entry+8])
		if tag == 0x0112 && typ == 3 && n >= 1 {
			v := int(order.Uint16(t[entry+8 : entry+10]))
			if v >= 1 && v <= 8 {
				return v
			}
			return 0
		}
		entry += 12
	}
	return 0
}

// xmpLabel scans raw image bytes for an XMP xmp:Label value. It accepts both
// the attribute form (xmp:Label="Rot") and the element form
// (<xmp:Label>Rot</xmp:Label>) and never trusts lengths from the file.
func xmpLabel(data []byte) string {
	const maxScan = 4 << 20
	if len(data) > maxScan {
		data = data[:maxScan]
	}
	if !bytes.Contains(data, []byte("xmpmeta")) && !bytes.Contains(data, []byte("xmp:Label")) {
		return ""
	}
	for _, key := range [][]byte{[]byte("xmp:Label=\""), []byte("xmp:Label='")} {
		if i := bytes.Index(data, key); i >= 0 {
			rest := data[i+len(key):]
			quote := key[len(key)-1]
			if end := bytes.IndexByte(rest, quote); end >= 0 {
				return cleanLabel(rest[:end])
			}
		}
	}
	open := []byte("<xmp:Label>")
	if i := bytes.Index(data, open); i >= 0 {
		rest := data[i+len(open):]
		if end := bytes.Index(rest, []byte("</xmp:Label>")); end >= 0 {
			return cleanLabel(rest[:end])
		}
	}
	return ""
}

func cleanLabel(raw []byte) string {
	if len(raw) > 64 {
		raw = raw[:64]
	}
	s := strings.TrimSpace(string(raw))
	var b strings.Builder
	for _, r := range s {
		if r >= 0x20 && r != 0x7f {
			b.WriteRune(r)
		}
	}
	return strings.TrimSpace(b.String())
}
