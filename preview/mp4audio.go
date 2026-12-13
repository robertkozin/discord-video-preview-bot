package preview

import "encoding/binary"

// mp4HasAudio reports whether an mp4 has an audio track (a trak whose handler
// is "soun"). ok is false when body has no readable moov box, so callers can
// treat a file they can't read as fine.
func mp4HasAudio(body []byte) (hasAudio, ok bool) {
	moov, found := mp4Box(body, "moov")
	if !found {
		return false, false
	}
	for rest := moov; ; {
		trak, after, found := mp4NextBox(rest, "trak")
		if !found {
			return false, true
		}
		rest = after
		mdia, found := mp4Box(trak, "mdia")
		if !found {
			continue
		}
		hdlr, found := mp4Box(mdia, "hdlr")
		// version/flags (4), pre_defined (4), handler_type (4)
		if found && len(hdlr) >= 12 && string(hdlr[8:12]) == "soun" {
			return true, true
		}
	}
}

// mp4Box returns the payload of the first box of type typ among the boxes in b.
func mp4Box(b []byte, typ string) ([]byte, bool) {
	payload, _, found := mp4NextBox(b, typ)
	return payload, found
}

// mp4NextBox finds the first box of type typ in b, and returns its payload and
// the bytes after it.
func mp4NextBox(b []byte, typ string) (payload, rest []byte, found bool) {
	for len(b) >= 8 {
		size := uint64(binary.BigEndian.Uint32(b))
		header := uint64(8)
		switch size {
		case 0: // to the end
			size = uint64(len(b))
		case 1: // 64-bit size after the type
			if len(b) < 16 {
				return nil, nil, false
			}
			size = binary.BigEndian.Uint64(b[8:])
			header = 16
		}
		if size < header || size > uint64(len(b)) {
			return nil, nil, false
		}
		if string(b[4:8]) == typ {
			return b[header:size], b[size:], true
		}
		b = b[size:]
	}
	return nil, nil, false
}
