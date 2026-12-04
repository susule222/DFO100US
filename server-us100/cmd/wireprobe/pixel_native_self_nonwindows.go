//go:build !windows

package main

import (
	"fmt"
	"net"
)

func bindPixelNativeSelf(_ net.Conn) (pixelLocalReader, func(), error) {
	return nil, nil, fmt.Errorf("Pixel native self observation requires local Windows")
}

func bindPixelNativeScene(_ net.Conn) (pixelLocalSceneReader, func(), error) {
	return nil, nil, fmt.Errorf("Pixel native scene observation requires local Windows")
}
