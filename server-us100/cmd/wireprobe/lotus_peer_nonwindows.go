//go:build !windows

package main

import (
	"fmt"
	"net"
)

func verifyLoopbackLotusPeer(_ net.Conn, _ string) error {
	return fmt.Errorf("local Lotus peer identity verification is only enabled on Windows")
}

func verifyLoopbackLotusPluginPeer(_ net.Conn) error {
	return fmt.Errorf("local Lotus plugin result verification is only enabled on Windows")
}
