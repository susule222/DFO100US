# US v2.24 creature growth

- The gateway awards one cumulative pet EXP per point of fatigue actually
  debited by an ordinary dungeon room charge. The existing character/run/map
  ledger owns replay handling. Zero-cost, duplicate, and rejected room charges
  do not award EXP. Character EXP is independent.
- Only the physical creature in Space 3 slot 26 is eligible. EXP belongs to the
  item (not the slot or the character). Older inventory rows without
  `creature_exp` start at their species' initial level; no historical EXP is
  reconstructed. A pet at its level cap no longer accumulates EXP. This change
  does not implement evolution or creature-EXP consumables.
- The client-side cumulative thresholds are from the US v2.24 unpacked binary
  (SHA-256 `6535add8f6362a9256a1fe589a9e0606ed3d02f025383778202b54a298186364`),
  setter `0x143e4a990`, table `0x14aba0580` (first entry is the threshold
  for Lv.2). Stock template exceptions come from the equipment index's
  `[creature species]` joined to `list/creature.lst`. For example,
  template 500990710 maps to script 50710, which starts at Lv.1 and caps at
  Lv.50; it reaches Lv.2 at 2 EXP.
- NOTI 102 handler `0x1434f7900` reads `u8 level, u8 evolved=0, u32 EXP`
  and updates the creature in slot 26 in place. NOTI 105 restores the same
  cumulative EXP and derived level by creature ID on login and inventory sync.
  NOTI 102 is independent of the client-to-server CMD 102 egg operation.

Verification: `go test ./cmd/wireprobe ./internal/inventory -run 'CreatureGrowth|CreatureExperienceStays|RoomFatigueRollsBack' -count=1`.
On a running fixed build, equip SD Azalea [Holy] and spend two real fatigue
points in a normal dungeon (two paid rooms without FP Express). Check Lv.2
in the creature window and confirm it persists after relogging.
