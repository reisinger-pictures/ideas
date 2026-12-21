package media

import (
	"bytes"
	"encoding/binary"
	"encoding/xml"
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

// xmpLabels returns every value of an XMP Label property in the file. Metadata
// may sit anywhere in the file (also after the image data), use any namespace
// prefix and either the attribute or the element form, so every xmpmeta packet
// is parsed with a forgiving XML decoder and the whole data is scanned instead
// of a fixed prefix. A marker that is not recognised fails open: the caller
// treats an unknown label as unmarked, therefore this errs on the side of
// collecting too many labels, never too few.
func xmpLabels(data []byte) []string {
	var labels []string
	seen := make(map[string]bool)
	add := func(v string) {
		v = cleanLabel([]byte(v))
		if v == "" || seen[v] {
			return
		}
		seen[v] = true
		labels = append(labels, v)
	}
	for rest := data; ; {
		i := bytes.Index(rest, []byte("<x:xmpmeta"))
		if i < 0 {
			break
		}
		rest = rest[i:]
		dec := xml.NewDecoder(bytes.NewReader(rest))
		dec.Strict = false
		inLabel := false
		for {
			tok, err := dec.Token()
			if err != nil {
				break
			}
			switch t := tok.(type) {
			case xml.StartElement:
				inLabel = t.Name.Local == "Label"
				for _, a := range t.Attr {
					if a.Name.Local == "Label" {
						add(a.Value)
					}
				}
			case xml.CharData:
				if inLabel {
					add(string(t))
				}
			case xml.EndElement:
				if t.Name.Local == "Label" {
					inLabel = false
				}
			}
		}
		j := bytes.Index(rest, []byte("</x:xmpmeta>"))
		if j < 0 {
			break
		}
		rest = rest[j+len("</x:xmpmeta>"):]
	}
	// Packets without the x:xmpmeta wrapper (or split over several segments)
	// still carry the property; this literal scan accepts any prefix and
	// whitespace around the assignment.
	literalLabels(data, add)
	return labels
}

// literalLabels finds Label="…", Label='…' and <…:Label>…</…:Label> anywhere in
// data and reports each value. It is a safety net, not a parser.
func literalLabels(data []byte, add func(string)) {
	const name = "Label"
	for off := 0; ; {
		i := bytes.Index(data[off:], []byte(name))
		if i < 0 {
			return
		}
		start := off + i
		p := start + len(name)
		// Skip the closing tag </…:Label>.
		if start > 0 && data[start-1] == '/' {
			off = p
			continue
		}
		q := p
		for q < len(data) && isXMLSpace(data[q]) {
			q++
		}
		switch {
		case q < len(data) && data[q] == '=':
			q++
			for q < len(data) && isXMLSpace(data[q]) {
				q++
			}
			if q < len(data) && (data[q] == '"' || data[q] == '\'') {
				quote := data[q]
				if end := bytes.IndexByte(data[q+1:], quote); end >= 0 {
					add(string(data[q+1 : q+1+end]))
				}
			}
		case q < len(data) && data[q] == '>':
			if end := bytes.Index(data[q+1:], []byte("</")); end >= 0 {
				add(string(data[q+1 : q+1+end]))
			}
		}
		off = p
	}
}

func isXMLSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n'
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
