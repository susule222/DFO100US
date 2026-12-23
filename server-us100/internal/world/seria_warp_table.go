package world

import "dfolan/internal/storage"

// clientSeriaWarpTable mirrors the 38 entries of PVF etc/seriaroom/seriaroomwarpinfo.etc
// (sha256: ad4673cf4cf2cf826fa69525afc9a63f55066799312cdaf4d5496f769ebcc1c2), which is the
// exclusive lookup table used by DFO.exe's ACK 1418 (0x1434b7270) handler when exiting
// Seria's Room via the bottom door.
var clientSeriaWarpTable = map[uint32]storage.WorldReturn{
	6:   {Town: 6, Area: 0, X: 836, Y: 163},
	9:   {Town: 9, Area: 0, X: 215, Y: 210},
	11:  {Town: 11, Area: 0, X: 2012, Y: 220},
	14:  {Town: 14, Area: 0, X: 321, Y: 212},
	17:  {Town: 17, Area: 1, X: 1320, Y: 190},
	18:  {Town: 18, Area: 3, X: 194, Y: 190},
	19:  {Town: 19, Area: 1, X: 780, Y: 179},
	20:  {Town: 20, Area: 1, X: 780, Y: 179},
	22:  {Town: 22, Area: 1, X: 929, Y: 220},
	30:  {Town: 30, Area: 1, X: 699, Y: 229},
	31:  {Town: 31, Area: 1, X: 1841, Y: 219},
	32:  {Town: 32, Area: 3, X: 704, Y: 208},
	39:  {Town: 39, Area: 0, X: 582, Y: 177},
	40:  {Town: 40, Area: 0, X: 470, Y: 180},
	41:  {Town: 41, Area: 1, X: 200, Y: 110},
	42:  {Town: 42, Area: 0, X: 143, Y: 214},
	43:  {Town: 43, Area: 0, X: 1177, Y: 482},
	46:  {Town: 46, Area: 0, X: 573, Y: 87},
	54:  {Town: 54, Area: 1, X: 1026, Y: 472},
	60:  {Town: 60, Area: 1, X: 1275, Y: 168},
	68:  {Town: 68, Area: 1, X: 589, Y: 152},
	70:  {Town: 70, Area: 1, X: 1320, Y: 190},
	80:  {Town: 80, Area: 0, X: 1242, Y: 220},
	92:  {Town: 92, Area: 0, X: 811, Y: 180},
	93:  {Town: 93, Area: 0, X: 811, Y: 180},
	97:  {Town: 97, Area: 0, X: 58, Y: 337},
	130: {Town: 130, Area: 0, X: 370, Y: 155},
	131: {Town: 131, Area: 0, X: 805, Y: 190},
	132: {Town: 132, Area: 0, X: 370, Y: 155},
	133: {Town: 133, Area: 0, X: 370, Y: 155},
	137: {Town: 137, Area: 0, X: 515, Y: 165},
	139: {Town: 139, Area: 0, X: 770, Y: 240},
	140: {Town: 140, Area: 0, X: 730, Y: 210},
	142: {Town: 142, Area: 0, X: 252, Y: 280},
	143: {Town: 143, Area: 1, X: 786, Y: 195},
	146: {Town: 146, Area: 1, X: 636, Y: 250},
	150: {Town: 150, Area: 0, X: 485, Y: 60},
	156: {Town: 156, Area: 0, X: 400, Y: 280},
}

func seriaWarpTarget(town uint32) (storage.WorldReturn, bool) {
	r, ok := clientSeriaWarpTable[town]
	return r, ok
}

func isClientSeriaWarpTown(town uint32) bool {
	_, ok := clientSeriaWarpTable[town]
	return ok
}

func isClientSeriaWarpDest(town, area uint32) bool {
	r, ok := clientSeriaWarpTable[town]
	return ok && r.Area == area
}

func cloneWorldReturn(r *storage.WorldReturn) *storage.WorldReturn {
	if r == nil {
		return nil
	}
	cp := *r
	return &cp
}

func cloneSeriaAnchor(a *storage.WorldSeriaAnchor) *storage.WorldSeriaAnchor {
	if a == nil {
		return nil
	}
	return &storage.WorldSeriaAnchor{
		Town:   a.Town,
		Area:   a.Area,
		Return: cloneWorldReturn(a.Return),
	}
}
