package protocol

import "fmt"

// CmdVideoCommunicator is Mia's Video Communicator request (Window 0x630).
// Verified in DFO_unpacked.exe:
//   - Sender 0x1438cadc9: sends CMD 467 (0x1D3) with an empty (0-byte) body.
//   - Registration 0x1434d01c4: registers 0x1D3 -> ACK handler 0x1434b1180.
//   - ACK handler 0x1434b1180:
//   - On failure (dl == 0): returns immediately; dispatcher reads u16 code.
//   - On success (dl != 0): reads u32 LE fee/reserved, u32 LE remainingGold,
//     then calls VideoCommunicatorUI::OnAck(this, remainingGold) (0x1438cb8c0),
//     which calls Inventory::SetGold(remainingGold, true) via vtbl[0x98]
//     and spawns the selected hologram NPC (type 0x21, e.g. 2000 or 2001).
const CmdVideoCommunicator uint16 = 467 // 0x1D3

// DecodeVideoCommunicatorRequest validates CMD 467 (0x1D3) plaintext.
// The client sends an empty body (possibly padded with zero bytes by the cipher).
func DecodeVideoCommunicatorRequest(p []byte) error {
	for _, b := range p {
		if b != 0 {
			return fmt.Errorf("unexpected non-zero byte in video communicator request")
		}
	}
	return nil
}

// VideoCommunicatorSuccess encodes ACK 467 (0x1D3) success payload (9 bytes):
//
//	u8  ok = 1
//	u32 fee (LE)
//	u32 remainingGold (LE)
func VideoCommunicatorSuccess(fee, remainingGold uint32) []byte {
	p := make([]byte, 0, 9)
	p = append(p, 1)
	p = add32(p, fee)
	p = add32(p, remainingGold)
	return p
}

// VideoCommunicatorRefused encodes ACK 467 (0x1D3) refusal payload:
//
//	u8  ok = 0
//	u16 code (LE; 10 = insufficient gold, 4 = generic refusal)
func VideoCommunicatorRefused(code uint16) []byte {
	return Refusal(code)
}
