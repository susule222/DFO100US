package main

import (
	"encoding/binary"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

const (
	tcpTableOwnerPIDAll = 5
	ipv4AddressFamily   = 2
	processQueryLimited = 0x1000
	processQueryInfo    = 0x0400
	processVMRead       = 0x0010
)

var (
	tcpOwnerTable = syscall.NewLazyDLL("iphlpapi.dll").NewProc("GetExtendedTcpTable")
	kernelProcess = syscall.NewLazyDLL("kernel32.dll")
	openLocalPID  = kernelProcess.NewProc("OpenProcess")
	queryImage    = kernelProcess.NewProc("QueryFullProcessImageNameW")
	processExit   = kernelProcess.NewProc("GetExitCodeProcess")
	listImages    = kernelProcess.NewProc("K32EnumProcessModules")
	modulePath    = kernelProcess.NewProc("K32GetModuleFileNameExW")
	readImage     = kernelProcess.NewProc("ReadProcessMemory")
)

func verifyLoopbackLotusPeer(c net.Conn, expected string) error {
	return verifyLoopbackLotusPeerImage(c, expected, nil)
}

func verifyLoopbackLotusPluginPeer(c net.Conn) error {
	stamp := lotusPluginResultStamp()
	return verifyLoopbackLotusPeerImage(c, lotusStockImageSHA, &stamp)
}

// The plugin-compatible path additionally verifies six mapped bytes in the
// identified main image. This is a local compatibility gate, not remote
// attestation. It never acquires memory-write or execution privileges.
func verifyLoopbackLotusPeerImage(c net.Conn, expected string, stamp *lotusMappedBytes) error {
	server, client, err := acceptedLoopbackTuple(c)
	if err != nil {
		return err
	}
	pid, err := owningLoopbackPID(client, server)
	if err != nil {
		return err
	}
	rights := uintptr(processQueryLimited)
	if stamp != nil {
		rights = processQueryInfo | processVMRead
	}
	handle, _, winerr := openLocalPID.Call(rights, 0, uintptr(pid))
	if handle == 0 {
		return fmt.Errorf("open loopback peer process: %w", winerr)
	}
	defer syscall.CloseHandle(syscall.Handle(handle))
	buf := make([]uint16, 32768)
	length := uint32(len(buf))
	ok, _, winerr := queryImage.Call(handle, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&length)))
	if ok == 0 || length == 0 || int(length) >= len(buf) {
		return fmt.Errorf("cannot identify loopback peer image: %v", winerr)
	}
	path := syscall.UTF16ToString(buf[:length])
	sha, err := wisdomPreviewFingerprint(path)
	if err != nil || sha != expected {
		return fmt.Errorf("loopback peer image does not match the pinned finish lab")
	}
	if stamp != nil {
		if err := checkLotusMappedBytes(handle, path, *stamp); err != nil {
			return err
		}
	}
	var code uint32
	ok, _, _ = processExit.Call(handle, uintptr(unsafe.Pointer(&code)))
	if ok == 0 || code != 259 {
		return fmt.Errorf("loopback peer process ended before verification")
	}
	if again, err := owningLoopbackPID(client, server); err != nil || again != pid {
		return fmt.Errorf("loopback peer socket owner changed during verification")
	}
	return nil
}

func checkLotusMappedBytes(handle uintptr, image string, stamp lotusMappedBytes) error {
	if stamp.rva == 0 || stamp.rva >= 1<<28 {
		return fmt.Errorf("invalid 618 mapped image offset")
	}
	base, err := findPinnedMappedImage(handle, image)
	if err != nil || base+uintptr(stamp.rva) <= base {
		return fmt.Errorf("no matching 618 mapped main image")
	}
	var got [6]byte
	if !readLocalGameMemory(handle, base+uintptr(stamp.rva), got[:]) || got != stamp.want {
		return fmt.Errorf("loopback peer is missing the mapped native 618 result branch")
	}
	return nil
}

func findPinnedMappedImage(handle uintptr, image string) (uintptr, error) {
	const maxModules = 4096
	modules := make([]uintptr, maxModules)
	var needed uint32
	width := unsafe.Sizeof(modules[0])
	ok, _, _ := listImages.Call(handle, uintptr(unsafe.Pointer(&modules[0])), uintptr(len(modules))*width,
		uintptr(unsafe.Pointer(&needed)))
	if ok == 0 || needed == 0 || uintptr(needed)%width != 0 || uintptr(needed)/width > maxModules {
		return 0, fmt.Errorf("could not enumerate the local peer's mapped images")
	}
	var base uintptr
	buf := make([]uint16, 32768)
	for _, candidate := range modules[:uintptr(needed)/width] {
		if candidate == 0 {
			continue
		}
		n, _, _ := modulePath.Call(handle, candidate, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		if n == 0 || n >= uintptr(len(buf)) ||
			!strings.EqualFold(filepath.Clean(syscall.UTF16ToString(buf[:n])), filepath.Clean(image)) {
			continue
		}
		if base != 0 {
			return 0, fmt.Errorf("ambiguous mapped main image")
		}
		base = candidate
	}
	if base == 0 {
		return 0, fmt.Errorf("no matching mapped main image")
	}
	return base, nil
}

func readLocalGameMemory(handle, address uintptr, dst []byte) bool {
	if address < 0x10000 || len(dst) == 0 || address+uintptr(len(dst)) <= address {
		return false
	}
	var read uintptr
	ok, _, _ := readImage.Call(handle, address, uintptr(unsafe.Pointer(&dst[0])),
		uintptr(len(dst)), uintptr(unsafe.Pointer(&read)))
	return ok != 0 && read == uintptr(len(dst))
}

func acceptedLoopbackTuple(c net.Conn) (server, client *net.TCPAddr, err error) {
	if c != nil {
		server, _ = c.LocalAddr().(*net.TCPAddr)
		client, _ = c.RemoteAddr().(*net.TCPAddr)
	}
	valid := func(a *net.TCPAddr) bool {
		return a != nil && a.IP.To4() != nil && a.IP.IsLoopback() && a.Port > 0 && a.Port < 65536
	}
	if !valid(server) || !valid(client) || server.Port == client.Port {
		return nil, nil, fmt.Errorf("a direct IPv4 loopback socket is required for 618 mode 2")
	}
	return server, client, nil
}

func owningLoopbackPID(local, remote *net.TCPAddr) (uint32, error) {
	var n uint32
	r, _, _ := tcpOwnerTable.Call(0, uintptr(unsafe.Pointer(&n)), 0, ipv4AddressFamily, tcpTableOwnerPIDAll, 0)
	for i := 0; i < 3 && r == 122 && n >= 4 && n <= 32<<20; i++ { // ERROR_INSUFFICIENT_BUFFER
		b := make([]byte, n)
		r, _, _ = tcpOwnerTable.Call(uintptr(unsafe.Pointer(&b[0])), uintptr(unsafe.Pointer(&n)), 0, ipv4AddressFamily, tcpTableOwnerPIDAll, 0)
		if r == 0 && int(n) <= len(b) {
			return matchTCPTableOwner(b[:n], local, remote)
		}
	}
	return 0, fmt.Errorf("unable to read bounded Windows TCP owner table (%d)", r)
}

func matchTCPTableOwner(b []byte, local, remote *net.TCPAddr) (uint32, error) {
	const row = 24 // MIB_TCPROW_OWNER_PID
	if len(b) < 4 || int(binary.LittleEndian.Uint32(b[:4])) > (len(b)-4)/row {
		return 0, fmt.Errorf("invalid Windows TCP owner table")
	}
	var pid uint32
	for i := 0; i < int(binary.LittleEndian.Uint32(b[:4])); i++ {
		r := b[4+i*row : 4+(i+1)*row]
		if binary.LittleEndian.Uint32(r) != 5 || // MIB_TCP_STATE_ESTAB
			!net.IP(r[4:8]).Equal(local.IP) || int(binary.BigEndian.Uint16(r[8:10])) != local.Port ||
			!net.IP(r[12:16]).Equal(remote.IP) || int(binary.BigEndian.Uint16(r[16:18])) != remote.Port {
			continue
		}
		if id := binary.LittleEndian.Uint32(r[20:]); id != 0 && pid == 0 {
			pid = id
		} else {
			return 0, fmt.Errorf("ambiguous loopback socket owner")
		}
	}
	if pid == 0 {
		return 0, fmt.Errorf("no established client-side loopback socket owner")
	}
	return pid, nil
}
