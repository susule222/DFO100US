package main

import (
	"debug/pe"
	"encoding/binary"
	"net"
	"os"
	"strings"
	"testing"
)

func TestLotusLabLoopbackSocketMustMatchTheActualPeerImage(t *testing.T) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	peer, err := net.Dial("tcp4", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = peer.Close() })
	server, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })
	a, b, err := acceptedLoopbackTuple(server)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := owningLoopbackPID(b, a)
	if err != nil || pid != uint32(os.Getpid()) {
		t.Fatalf("client-side Windows TCP socket owner: %d, %v", pid, err)
	}
	image, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	digest, err := wisdomPreviewFingerprint(image)
	if err != nil || verifyLoopbackLotusPeer(server, digest) != nil {
		t.Fatalf("known loopback peer did not match its own image: %v", err)
	}
	if err := verifyLoopbackLotusPeer(server, lotusFinishImageSHA); err == nil || !strings.Contains(err.Error(), "image does not match") {
		t.Fatalf("known test peer was incorrectly admitted as the lab image: %v", err)
	}
	// Read the real TCP owner's mapped executable. Use this test image's
	// initial executable bytes so no game files or test process code need
	// modification. A correct file alone is not enough for the mapped mode.
	f, err := pe.Open(image)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var stamp lotusMappedBytes
	for _, sec := range f.Sections {
		if sec.Name == ".text" && sec.VirtualSize >= uint32(len(stamp.want)) {
			stamp.rva = sec.VirtualAddress
			if _, err := sec.ReadAt(stamp.want[:], 0); err != nil {
				t.Fatal(err)
			}
			break
		}
	}
	if stamp.rva == 0 {
		t.Fatal("no mapped test code")
	}
	if err := verifyLoopbackLotusPeerImage(server, digest, &stamp); err != nil {
		t.Fatalf("exact mapped bytes on the local owner did not pass: %v", err)
	}
	stamp.want[2] ^= 0xff
	if err := verifyLoopbackLotusPeerImage(server, digest, &stamp); err == nil || !strings.Contains(err.Error(), "missing the mapped") {
		t.Fatalf("unchanged code admitted as a verified result patch: %v", err)
	}
	if err := verifyLoopbackLotusPluginPeer(server); err == nil {
		t.Fatal("test executable admitted as the stock Lotus candidate")
	}
	table := make([]byte, 4+2*24)
	binary.LittleEndian.PutUint32(table, 2)
	row := table[4:28]
	binary.LittleEndian.PutUint32(row, 5)
	copy(row[4:], b.IP.To4())
	binary.BigEndian.PutUint16(row[8:], uint16(b.Port))
	copy(row[12:], a.IP.To4())
	binary.BigEndian.PutUint16(row[16:], uint16(a.Port))
	binary.LittleEndian.PutUint32(row[20:], pid)
	copy(table[28:], row)
	if _, err := matchTCPTableOwner(table, b, a); err == nil {
		t.Fatal("admitted an ambiguous TCP owner")
	}
	if _, err := matchTCPTableOwner(table[:28], b, a); err == nil {
		t.Fatal("admitted a truncated TCP owner buffer")
	}
}
