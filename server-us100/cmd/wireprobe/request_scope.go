package main

import "dfolan/internal/game/protocol"

// Bounded game-command evidence. Commands listed here always have their body
// decoded, verified and retained, on every occurrence.
//
// The list is "ids whose bodies are always worth keeping", not "ids with a
// handler". The two sets overlap but are not equal, and the difference matters
// in one direction only: a command that HAS a handler and is missing here stops
// being decodable after BodySampleLimit occurrences, at which point its handler
// sees an unverified empty body and reports a checksum failure. Id 217 (the
// dungeon scene state the US100 client sends when it enters the transition) was
// exactly that trap until it was added below.
func observedGameRequest(id uint16) bool {
	if protocol.IsDNLCommand(id) || isGuildCommand(id) || protocol.IsMonsterCollectionCommand(id) || isRaidLobbyCommand(id) {
		return true
	}
	switch id {
	case 235, 236, 237, 238, 239, 240, 406, 408, 590, 591, 592, 593, 595, 603, 1928, 1929: // Expert job crafting, give-up, shop open/enter/close/repair/upgrade/enchant/disassemble, action, extraction, Monster Card upgrade/compound/portable enchant.
		return true
	case 21, 22, 23, 80, 81, 94, 95, 96, 100, 102, 134, 198, 201, 202, 204, 205, 206, 218, 219, 256, 260, 267, 268, 269, 270, 272, 305, 306, 309, 310, 315, 331, 338, 393, 404, 405, 409, 410, 430, 451, 462, 467, 483, 494, 500, 502, 507, 549, 554, 560, 643, 680, 681, 705, 706, 707, 777, 780, 782, 783, 806, 823, 874, 1200, 1201, 1346, 1395, 1405, 1406, 1417, 1418, 1421, 1422, 1423, 1424, 1430, 1431, 1436, 1438, 1449, 1452, 1453, 1460, 1461, 1468, 1469, 1470, 1491, 1492, 1538, 1551, 1564, 1565, 1647, 1700, 1704, 1706, 1718, 1726, 1727, 1728, 1729, 1730, 1731, 1734, 1745, 1793, 1794, 1795, 1798, 1799, 1800, 1801, 1802, 1803, 1804, 1805, 1810, 1832, 1833, 1834, 1835, 1836, 1876, 1880, 1964, 1970, 1982, 1983, 2038: // NPC shops, mailbox (94/95/96/134/315), upgrade/purify/grimoire/refine(430)/remodel(1734), avatar emblem socketing/generators/move, texture/option change, creature rename, echo megaphone, bead enchanting, limit cube/transformation/avatar transport, insignia gem socketing, creature egg hatch, account vault, membership claims, item actions, Magic Seal unseal, FP Express, event gifts/actions/queries/valentine/attendance, Customize, inventory locks, seen cinematics, story digest, Buff Enhancement (1421/1492), Quest Clear/Skip button (1422/1423/1449/1706/1726/1745), Guide Flags (1424), Explorer Club (all 8 tabs), Skin Storage, Epic Wish (1346), Epic Dictionary Craft (780), Title Book (404/405/409/560), Skill Reset, Skill Tree Switch (260), Dark Knight Combo (500/502), Class Advancement, NPC Favor (806/1704), Aura Teleport (462), Video Communicator (467), and DMarket (1727..1731): verify every occurrence
		return true
	case 0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 26, 27, 28, 29, 30, 31, 32, 33, 34, 35, 36, 37, 39, 42, 43, 44, 45, 46, 48, 50, 51, 52, 53, 54, 55, 56, 57, 58, 59, 62, 69, 70, 71, 72, 110, 112, 117, 118, 119, 120, 121, 132, 135, 143, 151, 166, 191, 195, 196, 211, 212, 217, 290, 291, 298, 299, 374, 375, 390, 433, 449, 450, 475, 512, 513, 514, 518, 519, 562, 563, 564, 585, 616, 623, 627, 635, 637, 667, 684, 848, 864, 873, 875, 1260, 1261, 1262, 1263, 1264, 1265, 1266, 1267, 1279, 1301, 1432, 1433, 1434, 1435, 1437, 1451, 1530, 1554, 1665, 1666, 1667, 1668, 1675, 1676, 1746:
		return true
	}
	return false
}

// BodySampleLimit is how many bodies are retained per not-yet-implemented
// command, per connection.
//
// Features that are not implemented are exactly the ones with no recovered
// packet layout, and until 36 their bodies were discarded by the whitelist
// above: a capture could show that the client sent command 407 fifty times
// and nothing about what it contained. Sampling a few of every command turns
// the next ordinary play session into the evidence needed to implement mail,
// avatars, the shop and item use from this client's own wire format instead
// of porting another build's opcodes.
//
// The cap is what keeps that affordable: one run has sent a single telemetry
// command over six thousand times, so retaining every body is not an option.
const BodySampleLimit = 8

// retainRequestBody reports whether this occurrence's plaintext should be
// kept. Implemented commands are always retained; everything else is sampled
// up to the cap and then counted as metadata only.
func retainRequestBody(id uint16, seen map[uint16]int) bool {
	if observedGameRequest(id) {
		return true
	}
	if seen == nil || seen[id] >= BodySampleLimit {
		return false
	}
	seen[id]++
	return true
}
