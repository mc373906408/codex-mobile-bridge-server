package transport

import (
	"encoding/binary"
	"testing"
)

func fieldBytes(n byte, b []byte) []byte { return append([]byte{n<<3 | 2, byte(len(b))}, b...) }
func reg(group, node string) []byte {
	b := fieldBytes(1, []byte(group))
	b = append(b, fieldBytes(2, []byte(node))...)
	b = append(b, 15<<3, 3)
	id, _ := NodeID(node)
	b = append(b, 0x85, 0x01)
	v := make([]byte, 4)
	binary.LittleEndian.PutUint32(v, id)
	b = append(b, v...)
	return fieldBytes(1, b)
}
func TestRegistrationRejectsDifferentGroupNodeAndUnknownPrivileges(t *testing.T) {
	good := reg("synthetic-group", "001")
	if err := ValidateRegistration(good, "synthetic-group", "001"); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		data        []byte
		group, node string
	}{
		{good, "other", "001"}, {good, "synthetic-group", "002"}, {[]byte{0xa1, 1}, "synthetic-group", "001"},
		{append(good, good...), "synthetic-group", "001"},
	} {
		if ValidateRegistration(test.data, test.group, test.node) == nil {
			t.Fatal("invalid registration admitted")
		}
	}
	b := good[2:]
	b = append(b, 11<<3, 1)
	if ValidateRegistration(fieldBytes(1, b), "synthetic-group", "001") == nil {
		t.Fatal("IKE permission admitted")
	}
}
func TestApplicationPacketCannotForgeSourceDestinationOrGenericProxy(t *testing.T) {
	b := make([]byte, 16)
	b[0] = 0x80 | 33
	src, _ := NodeID("001")
	dst, _ := NodeID("002")
	binary.BigEndian.PutUint32(b[8:12], src)
	binary.BigEndian.PutUint32(b[12:16], dst)
	if ValidatePacket(b, "001", "002") != nil {
		t.Fatal("valid application packet denied")
	}
	for _, kind := range []byte{1, 2, 3, 4, 17, 22, 25, 26} {
		bad := append([]byte{}, b...)
		bad[0] = 0x80 | kind
		if ValidatePacket(bad, "001", "002") == nil {
			t.Fatal("non-application forwarding admitted", kind)
		}
	}
	if ValidatePacket(b, "002", "001") == nil {
		t.Fatal("forged source admitted")
	}
	binary.BigEndian.PutUint32(b[12:16], 9999)
	if ValidatePacket(b, "001", "002") == nil {
		t.Fatal("unknown destination admitted")
	}
}
