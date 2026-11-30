package character

import (
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
)

// This projection covers the two verified v2.24 Ghostblade passives.
// swordman.chr [growtype 6] (wire advancement 5) contains 305 1 1 and 281 1 1.
// Do not infer free ranks for every zero-cost skill or import all of that
// block: it also contains active skills that the client can purchase with SP.
func (s *Service) advancementSkillGrants(role storage.Character, state State) []protocol.EntrySkill {
	const source = "53ed298dbd69f43e28cbe4b3fa09a4c77d02eaf31d579e27e9477663c924fe69"
	const swordmanCHR = "4a65abca7d4501d2d19652f1e68839da3c7ac52094596c31867ff1cdf2ba30a4"
	if s == nil || !s.V224 || s.Learning == nil || role.Profession != 0 || state.Advancement != 5 ||
		state.Level < 15 || state.SourceSHA256 != swordmanCHR || role.ConfigVersion != source ||
		s.Catalog.Source.Checksum != source || s.Learning.Source.Checksum != source ||
		s.Catalog.Professions[role.Profession].RawSHA256 != swordmanCHR {
		return nil
	}
	var out []protocol.EntrySkill
	for _, p := range [...]struct {
		id     uint16
		digest string
	}{
		{281, "d627a780fb8814ce98d42b1d8c7e6cacf67673413f3197584557b87cc620f5af"}, // Ghostman
		{305, "f372d9cd0172551b8f9fe132443885cf406d519f1e94d6f2210dae5c91d52d5c"}, // Leather Armor Mastery
	} {
		d := s.Learning.index[role.Profession][p.id]
		price := d.Ints("[purchase cost]")
		if d.SHA256 == p.digest && d.ForAdvancementAwakening(int(state.Advancement), int(state.Awakening)) &&
			!d.Active() && !d.IsTechnique() && len(price) == 1 && price[0] == 0 && d.rankNeed(1) <= int(state.Level) {
			out = append(out, protocol.EntrySkill{ID: p.id, Level: 1})
		}
	}
	return out
}
