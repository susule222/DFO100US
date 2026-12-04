package main

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/catalog/pvf"
	"dfolan/internal/dungeon"
	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
)

// wisdomReplayPickupScene is held by the trusted isolated room runner, not
// reconstructed from CMD43. Do not install it on the ordinary world route.
type wisdomReplayPickupScene struct {
	store  *storage.Store
	spec   catalog.WisdomFragmentSpec
	rules  inventory.BagRules
	scope  events.WisdomTerminalScope
	object uint32
	actor  uint16
}

// attachWisdomTerminalClear is the bridge from the trusted isolated combat
// runner to the existing world pickup dispatcher. There is no wire command
// capable of attaching a clear or choosing its drop. The paid entry is
// checked again in storage; a normal dungeon or an empty preview cannot arm it.
func (w *worldSession) attachWisdomTerminalClear(ctx context.Context, spec catalog.WisdomFragmentSpec,
	rules inventory.BagRules, clear events.WisdomTerminalClear, object uint32,
) ([]outboundPacket, error) {
	if !w.nativeWisdomEntryRun() || w.characters == nil || w.characters.Store == nil {
		return nil, fmt.Errorf("Wisdom clear has no matching isolated paid world session")
	}
	if w.wisdom.arcade != nil {
		s := w.ownedWisdomArcade()
		if s == nil || !s.scene.OwnsClear(clear) {
			return nil, fmt.Errorf("4165 clear is not from the bound source arcade")
		}
	}
	if old := w.wisdomTerminalPickup; old != nil && (old.object != object || old.scope.Run != w.activeDungeon.RunID) {
		return nil, fmt.Errorf("Wisdom world session already bound to another terminal object")
	}
	scene, frames, err := publishWisdomReplayFragment(ctx, w.characters.Store, w.wisdom.entry.spec, spec,
		rules, clear, w.activeDungeon, w.role, object)
	if err != nil {
		return nil, err
	}
	w.wisdomTerminalPickup = &scene
	if len(frames) != 0 {
		// The source DGN hunts the scripted terminal fixture, not the
		// pillar and not an ordinary boss. Publish the one proven drop
		// before enabling the normal results transition. The writer sets
		// completionSent only after emitting this marker.
		frames = append(frames, outboundPacket{"dungeon_clear_enabled", 0, 31, protocol.DungeonClearEnabled()})
	}
	return frames, nil
}

func (w *worldSession) wisdomTerminalSettled() bool {
	if !w.nativeWisdomEntryRun() || w.wisdomTerminalPickup == nil || w.characters == nil ||
		w.characters.Store != w.wisdomTerminalPickup.store || w.account != w.role.AccountID {
		return false
	}
	active, err := wisdomTerminalRoomScope(w.activeDungeon, w.role)
	return err == nil && w.wisdomTerminalPickup.matches(active, w.role)
}

func (w *worldSession) pickupBoundWisdomTerminal(p []byte) ([]outboundPacket, error) {
	if !w.nativeWisdomEntryRun() || w.wisdomTerminalPickup == nil || w.characters == nil ||
		w.wisdomTerminalPickup.store != w.characters.Store || w.account != w.role.AccountID {
		return nil, fmt.Errorf("Wisdom preview pickup requires a trusted terminal scene")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	saved, out, err := w.wisdomTerminalPickup.pickupFromRoom(ctx, w.activeDungeon, w.role, p)
	if err != nil {
		return nil, err
	}
	saved.WireID = w.role.WireID
	w.role = saved
	return out, nil
}

func wisdomTerminalRoomScope(run *dungeon.Session, role storage.Character) (events.WisdomTerminalScope, error) {
	if run == nil || !run.Loaded || run.Definition.ID != catalog.WisdomDungeonID ||
		run.Room.Map != catalog.WisdomDungeonBoss || !run.Room.Boss || [2]byte{run.Room.X, run.Room.Y} != run.Maze.Boss {
		return events.WisdomTerminalScope{}, fmt.Errorf("no matching loaded Wisdom terminal room")
	}
	return events.WisdomTerminalScope{
		Account: role.AccountID, Role: role.ID, Source: role.ConfigVersion, Run: run.RunID, Room: run.Room.Map,
	}, nil
}

// publishWisdomReplayFragment forms one ordinary NOTI38 containing the
// candidate source material, using the scripted terminal actor as the
// death anchor. It consumes a trusted terminal proof, never a raw CMD39.
// This isolates the wire shape; it does not claim a historical drop roll
// or that the client renders a drop on this actor without live validation.
func publishWisdomReplayFragment(ctx context.Context, store *storage.Store, admission catalog.WisdomAdmissionSpec,
	spec catalog.WisdomFragmentSpec, rules inventory.BagRules, clear events.WisdomTerminalClear,
	run *dungeon.Session, role storage.Character, object uint32,
) (wisdomReplayPickupScene, []outboundPacket, error) {
	active, err := wisdomTerminalRoomScope(run, role)
	if err != nil {
		return wisdomReplayPickupScene{}, nil, err
	}
	scope, pillar, terminal, ok := clear.Facts()
	s := wisdomReplayPickupScene{store: store, spec: spec, rules: rules, scope: scope, object: object, actor: role.WireID}
	if !ok || !s.matches(active, role) || object == uint32(role.WireID) || pillar == role.WireID || terminal == role.WireID {
		return wisdomReplayPickupScene{}, nil, fmt.Errorf("Wisdom publication role, proof or scene identity mismatch")
	}
	fixed := make(map[uint16]uint32, len(run.Monsters))
	for _, actor := range run.Monsters {
		fixed[actor.Entity] = actor.Template
	}
	if len(fixed) != len(run.Monsters) || !clear.MatchesFixedActors(fixed) {
		return wisdomReplayPickupScene{}, nil, fmt.Errorf("Wisdom publication proof did not witness the published fixed actors")
	}
	for _, monsters := range run.Visited {
		for _, monster := range monsters {
			if uint32(monster.Entity) == object {
				return wisdomReplayPickupScene{}, nil, fmt.Errorf("Wisdom publication object overlaps an allocated room actor")
			}
		}
	}
	var payload []byte
	announced, err := store.PrepareWisdomReplayClearAndFragment(ctx, admission, spec, clear, object,
		func(d storage.WisdomReplayDrop) error {
			row, err := wisdomReplayFragmentDropRecord(d, s.actor)
			if err != nil {
				return err
			}
			payload, err = protocol.MonsterDeathDrops(terminal, []protocol.SceneDrop{row})
			return err
		})
	if err != nil {
		return wisdomReplayPickupScene{}, nil, err
	}
	if !announced {
		return s, nil, nil
	}
	return s, []outboundPacket{{"wisdom_terminal_fragment_publication", 0, 38, payload}}, nil
}

func (s wisdomReplayPickupScene) pickupFromRoom(ctx context.Context, run *dungeon.Session, current storage.Character,
	payload []byte,
) (storage.Character, []outboundPacket, error) {
	active, err := wisdomTerminalRoomScope(run, current)
	if err != nil {
		return current, nil, err
	}
	return s.pickup(ctx, active, current, payload)
}

func (s wisdomReplayPickupScene) matches(active events.WisdomTerminalScope, role storage.Character) bool {
	return s.store != nil && active == s.scope && active.Matches(s.spec.Source()) &&
		role.AccountID == active.Account && role.ID == active.Role && role.ConfigVersion == active.Source &&
		s.actor > 0 && s.actor < 65535 && role.WireID == s.actor
}

func stageWisdomReplayPickupScene(ctx context.Context, store *storage.Store, spec catalog.WisdomFragmentSpec,
	rules inventory.BagRules, clear events.WisdomTerminalClear, role storage.Character, object uint32,
) (wisdomReplayPickupScene, []byte, error) {
	scope, _, _, ok := clear.Facts()
	s := wisdomReplayPickupScene{store: store, spec: spec, rules: rules, scope: scope, object: object, actor: role.WireID}
	if !ok || !s.matches(scope, role) {
		return wisdomReplayPickupScene{}, nil, fmt.Errorf("Wisdom pickup scene role or clear mismatch")
	}
	drop, err := store.StageWisdomReplayFragment(ctx, spec, clear, object)
	if err != nil {
		return wisdomReplayPickupScene{}, nil, err
	}
	row, err := encodeWisdomReplaySceneDrop(drop, s.actor)
	if err != nil {
		return wisdomReplayPickupScene{}, nil, err
	}
	return s, row, nil
}

// pickup accepts the same plaintext and emits the same ordinary item reply
// sequence as the real CMD43 dispatcher. active and current are trusted room
// state; the pickup payload does not get to nominate a room, role or item.
func (s wisdomReplayPickupScene) pickup(ctx context.Context, active events.WisdomTerminalScope, current storage.Character,
	payload []byte,
) (storage.Character, []outboundPacket, error) {
	request, err := protocol.DecodePickup(payload)
	if err != nil {
		return current, nil, err
	}
	if !s.matches(active, current) || request.Object != s.object {
		return current, nil, fmt.Errorf("Wisdom pickup does not match the active scene")
	}
	makeInventory := func(raw json.RawMessage) ([]byte, error) {
		bag, err := inventory.ReadBag(raw)
		if err != nil {
			return nil, err
		}
		return protocol.US224InventoryUpdate(bag.Rows())
	}
	var sceneRemoved, inventoryUpdated []byte
	grant := grantWisdomReplayFragment(s.rules)
	saved, _, applied, err := s.store.PickupWisdomReplayFragment(ctx, s.spec, s.scope, s.object,
		func(latest storage.Character, item catalog.LootItem, amount uint32) (json.RawMessage, uint16, error) {
			raw, slot, err := grant(latest, item, amount)
			if err != nil {
				return nil, 0, err
			}
			// An encoding error must not commit the grant or consume the drop.
			sceneRemoved, err = protocol.PickupConfirmed(s.object, s.actor, slot, false)
			if err != nil {
				return nil, 0, err
			}
			inventoryUpdated, err = makeInventory(raw)
			return raw, slot, err
		})
	if err != nil {
		return current, nil, err
	}
	if !applied {
		inventoryUpdated, err = makeInventory(saved.State)
		if err != nil {
			return current, nil, err
		}
	}
	plan := []outboundPacket{{"wisdom_pickup_ack", 1, 43, []byte{1}}}
	if applied {
		plan = append(plan, outboundPacket{"wisdom_pickup_scene_removed", 0, 39, sceneRemoved})
	}
	plan = append(plan, outboundPacket{"wisdom_pickup_inventory_updated", 0, 14, inventoryUpdated})
	saved.WireID = s.actor
	return saved, plan, nil
}

// This is a generic stackable scene row/readback, not a Wisdom-specific ACK.
// The live dungeon never emits this offline preview.
func encodeWisdomReplaySceneDrop(d storage.WisdomReplayDrop, actor uint16) ([]byte, error) {
	if d.PickedInto != 0 {
		return nil, nil
	}
	row, err := wisdomReplayFragmentDropRecord(d, actor)
	if err != nil {
		return nil, err
	}
	return protocol.OrdinarySceneDropRecord(row)
}

func wisdomReplayFragmentDropRecord(d storage.WisdomReplayDrop, actor uint16) (protocol.SceneDrop, error) {
	if d.Template != catalog.WisdomCrystalFragment || d.Amount != 1 {
		return protocol.SceneDrop{}, fmt.Errorf("invalid Wisdom fragment preview")
	}
	return protocol.SceneDrop{
		Object: d.Object, Item: protocol.OrdinaryItem(1, d.Template, d.Amount), Sentinel: 65535, Owner: actor,
	}, nil
}

func grantWisdomReplayFragment(rules inventory.BagRules) func(storage.Character, catalog.LootItem, uint32) (json.RawMessage, uint16, error) {
	return func(role storage.Character, item catalog.LootItem, amount uint32) (json.RawMessage, uint16, error) {
		if item.Kind != "stackable" || item.ID != catalog.WisdomCrystalFragment || amount != 1 {
			return nil, 0, fmt.Errorf("unsupported Wisdom fragment pickup")
		}
		bag, err := inventory.ReadBag(role.State)
		if err != nil {
			return nil, 0, err
		}
		c := catalog.LootCatalog{Source: pvf.ArchiveSnapshot{Checksum: role.ConfigVersion}, Items: map[uint32]catalog.LootItem{item.ID: item}}
		bag, slot, err := bag.Add(c, rules, item.ID, amount)
		if err != nil {
			return nil, 0, err
		}
		raw, err := inventory.SaveBag(role.State, bag)
		return raw, slot, err
	}
}
