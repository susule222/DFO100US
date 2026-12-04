//go:build windows

package main

import "net"

func bindWisdomNativeArcade(c net.Conn) (wisdomLocalRoomReader, func(), error) {
	handle, base, closeImage, err := bindPinnedLocalV224(c, "Wisdom")
	if err != nil {
		return nil, nil, err
	}
	return func() (wisdomNativeRoom, error) {
		return readWisdomNativeRoom(base, func(address uintptr, dst []byte) bool {
			return readLocalGameMemory(handle, address, dst)
		})
	}, closeImage, nil
}
