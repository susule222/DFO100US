//go:build !windows

package main

import (
	"fmt"
	"net"
)

func bindWisdomNativeArcade(_ net.Conn) (wisdomLocalRoomReader, func(), error) {
	return nil, nil, fmt.Errorf("Wisdom native arcade observation requires local Windows")
}
