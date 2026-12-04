package main

const lotusStockImageSHA = "5d276d08faca85a19846ea7e595e999316440bec97e4476239b117740f662931"

type lotusMappedBytes struct {
	rva  uint32
	want [6]byte
}

func lotusPluginResultStamp() lotusMappedBytes {
	return lotusMappedBytes{0x602859, [6]byte{0x90, 0x90, 0x90, 0x90, 0x90, 0x90}}
}
