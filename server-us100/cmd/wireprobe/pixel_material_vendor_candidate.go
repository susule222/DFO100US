package main

import (
	"context"
	"fmt"
	"math"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
)

// pixelMaterialScene is supplied by the isolated runner after checking
// its local town interaction. It is not a wire schema or a scene teleport.
type pixelMaterialScene struct {
	owner           storage.PixelFatigueOwner
	area, npc, shop uint16
	x, y            uint32
	grade           uint8
	endingDiscount  bool
}

// pixelMaterialPanel records a successful virtual open from the trusted
// local interaction. The window opens client-side from the NPC's dialogue;
// this handle is internal to the offline runner, not a network reply.
type pixelMaterialPanel struct {
	scene  pixelMaterialScene
	day    string
	window uint16
}

type pixelMaterialVendorReplay struct {
	activity pixelActivityReplay
	profile  catalog.PixelMaterialVendor
	town     catalog.PixelTownBootstrap
	scene    pixelMaterialScene
}

func (r pixelMaterialVendorReplay) matches(active storage.PixelFatigueOwner, scene pixelMaterialScene) bool {
	area, npc, shop, x, y, ok := r.profile.Scope()
	return ok && active == r.activity.who && scene.owner == active && scene == r.scene &&
		scene.area == area && scene.npc == npc && scene.shop == shop && scene.x == x && scene.y == y &&
		scene.grade == 0 && !scene.endingDiscount
}

func (r pixelMaterialVendorReplay) open(ctx context.Context, store *storage.Store, active storage.PixelFatigueOwner,
	scene pixelMaterialScene, day string, now time.Time,
) (pixelMaterialPanel, outboundPacket, error) {
	if store == nil || !r.matches(active, scene) {
		return pixelMaterialPanel{}, outboundPacket{}, fmt.Errorf("no matching isolated Pixel material shop scene")
	}
	_, frame, err := r.activity.resumeFirstTown(ctx, store, active, r.town, day, now)
	if err != nil {
		return pixelMaterialPanel{}, outboundPacket{}, err
	}
	return pixelMaterialPanel{scene: scene, day: day, window: catalog.PixelMaterialWindowType}, frame, nil
}

// buyFromPanel is a replay boundary, not a live gateway handler. The panel
// handle and operation receipt come from the runner, not from CMD681.
func (r pixelMaterialVendorReplay) buyFromPanel(ctx context.Context, store *storage.Store, active storage.PixelFatigueOwner,
	scene pixelMaterialScene, panel pixelMaterialPanel, day, operation string, cmd uint16, body []byte, now time.Time,
) ([]outboundPacket, bool, error) {
	if store == nil || !r.matches(active, scene) || panel.scene != scene ||
		panel.day != day || panel.window != catalog.PixelMaterialWindowType {
		return nil, false, fmt.Errorf("no matching opened Pixel material panel")
	}
	req, err := protocol.DecodePixelNormalShopWire(cmd, body)
	if err != nil {
		return nil, false, err
	}
	if req.Shop != uint32(panel.scene.shop) || req.SourceNPC != uint32(panel.scene.npc) ||
		req.LocalItem > math.MaxUint16 || !r.profile.Offers(uint16(req.LocalItem)) {
		return nil, false, fmt.Errorf("Pixel material request does not match the isolated shop panel")
	}
	status, applied, err := r.purchase(ctx, store, active, scene, day, operation, uint16(req.LocalItem), req.Quantity, now)
	if err != nil {
		return nil, false, err
	}
	return []outboundPacket{
		status,
		{"pixel_material_purchase_ack", 1, protocol.CmdEventQuery, protocol.PixelNormalShopACK()},
	}, applied, nil
}

// purchase consumes only the trusted normalized item/quantity.
func (r pixelMaterialVendorReplay) purchase(ctx context.Context, store *storage.Store, active storage.PixelFatigueOwner,
	scene pixelMaterialScene, day, operation string, item, count uint16, now time.Time,
) (outboundPacket, bool, error) {
	if store == nil || !r.matches(active, scene) {
		return outboundPacket{}, false, fmt.Errorf("no matching isolated Pixel material shop scene")
	}
	var status outboundPacket
	applied, err := store.PreparePixelMaterialPurchase(ctx, active, r.activity.fatigue, r.town, r.profile, day, operation, item, count,
		func(view storage.PixelCandidateView) (err error) {
			status, err = r.activity.project(view, now)
			return err
		})
	if err != nil {
		return outboundPacket{}, false, err
	}
	return status, applied, nil
}
