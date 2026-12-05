// Package transport validates the pinned VNT application protocol at admission.
package transport

import (
	"encoding/binary"
	"errors"
	"strconv"
)

var ErrRegistration = errors.New("transport registration rejected")

func NodeID(node string) (uint32, error) {
	if len(node) < 1 || len(node) > 9 {
		return 0, ErrRegistration
	}
	n, err := strconv.ParseUint("1"+node, 10, 32)
	if err != nil {
		return 0, ErrRegistration
	}
	return uint32(n), nil
}

type field struct {
	number, wire uint64
	bytes        []byte
	value        uint64
}

func fields(data []byte) ([]field, error) {
	var result []field
	for len(data) > 0 {
		tag, n := binary.Uvarint(data)
		if n <= 0 || tag>>3 == 0 {
			return nil, ErrRegistration
		}
		data = data[n:]
		f := field{number: tag >> 3, wire: tag & 7}
		switch f.wire {
		case 0:
			v, n := binary.Uvarint(data)
			if n <= 0 {
				return nil, ErrRegistration
			}
			f.value = v
			data = data[n:]
		case 5:
			if len(data) < 4 {
				return nil, ErrRegistration
			}
			f.value = uint64(binary.LittleEndian.Uint32(data))
			data = data[4:]
		case 2:
			l, n := binary.Uvarint(data)
			if n <= 0 || l > uint64(len(data)-n) {
				return nil, ErrRegistration
			}
			data = data[n:]
			f.bytes = data[:int(l)]
			data = data[int(l):]
		default:
			return nil, ErrRegistration
		}
		result = append(result, f)
		if len(result) > 32 {
			return nil, ErrRegistration
		}
	}
	return result, nil
}

// The first frame is RequestMessage.reg (protobuf), before any opaque traffic.
// Duplicate/unknown fields are rejected to prevent parser interpretation differences.
func ValidateRegistration(data []byte, group, node string) error {
	if len(data) > 4096 {
		return ErrRegistration
	}
	top, err := fields(data)
	if err != nil || len(top) != 1 || top[0].number != 1 || top[0].wire != 2 {
		return ErrRegistration
	}
	reg, err := fields(top[0].bytes)
	if err != nil {
		return err
	}
	id, err := NodeID(node)
	if err != nil {
		return err
	}
	seen := map[uint64]bool{}
	for _, f := range reg {
		if seen[f.number] {
			return ErrRegistration
		}
		seen[f.number] = true
		switch f.number {
		case 1:
			if f.wire != 2 || string(f.bytes) != group {
				return ErrRegistration
			}
		case 2:
			if f.wire != 2 || string(f.bytes) != node {
				return ErrRegistration
			}
		case 3, 16:
			if f.wire != 5 || f.value != uint64(id) {
				return ErrRegistration
			}
		case 4, 5, 6:
			if f.wire != 2 || len(f.bytes) > 128 {
				return ErrRegistration
			}
		case 7, 9, 11, 12:
			if f.wire != 0 || f.value != 0 {
				return ErrRegistration
			}
		case 8:
			if f.wire != 5 || f.value != 0 {
				return ErrRegistration
			}
		case 14:
			if f.wire != 2 || len(f.bytes) != 32 {
				return ErrRegistration
			}
		case 15:
			if f.wire != 0 || f.value != 3 {
				return ErrRegistration
			}
		default:
			return ErrRegistration
		}
	}
	if !seen[1] || !seen[2] || !seen[15] || !seen[16] {
		return ErrRegistration
	}
	return nil
}

// Registered application nodes cannot send general IP/ethernet forwarding frames
// or a second registration. VNTS additionally enforces source and group membership.
func ValidatePacket(data []byte, node, peer string) error {
	if len(data) < 16 || len(data) > 65536 || data[0]&0x80 == 0 {
		return ErrRegistration
	}
	source, _ := NodeID(node)
	dest, _ := NodeID(peer)
	packetSource := binary.BigEndian.Uint32(data[8:12])
	packetDest := binary.BigEndian.Uint32(data[12:16])
	message := data[0] & 0x7f
	if data[2]&0x40 != 0 {
		if packetSource == 0 && packetDest == 0 && ((message == 7 && len(data) == 32) || (message == 14 && len(data) <= 256)) {
			return nil
		}
		if message == 6 && packetSource == source && packetDest == 0 && len(data) == 24 {
			return nil
		}
		return ErrRegistration
	}
	if packetSource != source || packetDest != dest {
		return ErrRegistration
	}
	switch message {
	case 33, 5, 6, 7, 8, 9, 10, 11, 12:
	default:
		return ErrRegistration
	}
	return nil
}

// ProbeHandshake classifies only the two VNTS-assisted negotiation messages.
// Call after ValidatePacket has verified the application header and its nodes.
func ProbeHandshake(data []byte) (reply, probe bool) {
	message := data[0] & 0x7f
	return message == 10, message == 9 || message == 10
}
