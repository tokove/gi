package bedrock

import (
	"encoding/binary"
	"errors"
	"hash/crc32"
	"io"
)

var errFrame = errors.New("bedrock: invalid event stream frame")

// Bedrock uses AWS event stream framing. Verify the prelude before using
// either length and the trailing checksum before exposing any JSON.
func readFrame(r io.Reader) (string, []byte, error) {
	var prelude [12]byte
	if _, err := io.ReadFull(r, prelude[:]); err != nil {
		return "", nil, err
	}
	be := binary.BigEndian
	total, headers := be.Uint32(prelude[:]), be.Uint32(prelude[4:])
	if crc32.ChecksumIEEE(prelude[:8]) != be.Uint32(prelude[8:]) || total < 16 || headers > 128<<10 || headers > total-16 || total-16-headers > 16<<20 {
		return "", nil, errFrame
	}
	rest := make([]byte, total-12)
	if _, err := io.ReadFull(r, rest); err != nil {
		if err == io.EOF {
			err = io.ErrUnexpectedEOF
		}
		return "", nil, err
	}
	contents := rest[:len(rest)-4]
	if crc32.Update(crc32.ChecksumIEEE(prelude[:]), crc32.IEEETable, contents) != be.Uint32(rest[len(contents):]) {
		return "", nil, errFrame
	}
	kind, err := eventType(contents[:headers])
	if err != nil {
		return "", nil, err
	}
	return kind, contents[headers:], nil
}

// Only :event-type is needed. Skip other header values using their wire
// widths so an exception or a malformed header never becomes a model event.
func eventType(h []byte) (string, error) {
	var event string
	for len(h) > 0 {
		n := int(h[0])
		if n == 0 || n+2 > len(h) {
			return "", errFrame
		}
		name, kind := string(h[1:n+1]), h[n+1]
		h = h[n+2:]
		widths := [...]int{0, 0, 1, 2, 4, 8, -1, -1, 8, 16}
		if int(kind) >= len(widths) {
			return "", errFrame
		}
		width := widths[kind]
		if width < 0 {
			if len(h) < 2 {
				return "", errFrame
			}
			width = int(binary.BigEndian.Uint16(h))
			h = h[2:]
		}
		if width > len(h) {
			return "", errFrame
		}
		switch name {
		case ":event-type":
			if kind != 7 || event != "" || width == 0 {
				return "", errFrame
			}
			event = string(h[:width])
		case ":message-type":
			if kind != 7 || string(h[:width]) != "event" {
				return "", errors.New("bedrock: service exception")
			}
		}
		h = h[width:]
	}
	if event == "" {
		return "", errFrame
	}
	return event, nil
}
