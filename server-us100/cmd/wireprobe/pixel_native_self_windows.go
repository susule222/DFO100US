package main

import (
	"fmt"
	"net"
	"syscall"
	"unsafe"
)

func bindPinnedLocalV224(c net.Conn, purpose string) (uintptr, uintptr, func(), error) {
	server, client, err := acceptedLoopbackTuple(c)
	if err != nil {
		return 0, 0, nil, err
	}
	pid, err := owningLoopbackPID(client, server)
	if err != nil {
		return 0, 0, nil, err
	}
	handle, _, _ := openLocalPID.Call(processQueryInfo|processVMRead, 0, uintptr(pid))
	if handle == 0 {
		return 0, 0, nil, fmt.Errorf("cannot read the local %s peer", purpose)
	}
	closeImage := func() { _ = syscall.CloseHandle(syscall.Handle(handle)) }
	buf := make([]uint16, 32768)
	n := uint32(len(buf))
	ok, _, _ := queryImage.Call(handle, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&n)))
	if ok == 0 || n == 0 || int(n) >= len(buf) {
		closeImage()
		return 0, 0, nil, fmt.Errorf("cannot pin the local %s peer image", purpose)
	}
	path := syscall.UTF16ToString(buf[:n])
	sha, err := wisdomPreviewFingerprint(path)
	if err != nil || sha != lotusStockImageSHA {
		closeImage()
		return 0, 0, nil, fmt.Errorf("unmatched V224 image for local %s observations", purpose)
	}
	base, err := findPinnedMappedImage(handle, path)
	if err != nil {
		closeImage()
		return 0, 0, nil, err
	}
	if again, err := owningLoopbackPID(client, server); err != nil || again != pid {
		closeImage()
		return 0, 0, nil, fmt.Errorf("local %s peer changed during binding", purpose)
	}
	return handle, base, closeImage, nil
}

func bindPixelNativeSelf(c net.Conn) (pixelLocalReader, func(), error) {
	handle, base, closeImage, err := bindPinnedLocalV224(c, "Pixel")
	if err != nil {
		return nil, nil, err
	}
	return func() (pixelNativeSelf, error) {
		return readPixelNativeSelf(base, func(address uintptr, dst []byte) bool {
			return readLocalGameMemory(handle, address, dst)
		})
	}, closeImage, nil
}

func bindPixelNativeScene(c net.Conn) (pixelLocalSceneReader, func(), error) {
	handle, base, closeImage, err := bindPinnedLocalV224(c, "Pixel")
	if err != nil {
		return nil, nil, err
	}
	return func() (pixelNativeScene, error) {
		return readPixelNativeScene(base, func(address uintptr, dst []byte) bool {
			return readLocalGameMemory(handle, address, dst)
		})
	}, closeImage, nil
}
