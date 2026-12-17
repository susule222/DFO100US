package main

import (
	"container/heap"
	"math"
	"math/rand"
)

type townNavGrid struct {
	fingerprint uint64
	minX, minY  int32
	cellW       int32
	cellH       int32
	cols, rows  int
	walk        []bool
	clearance   []uint8
	comp        []int32
}

func walkableFingerprint(walkable [][4]int32) uint64 {
	h := uint64(len(walkable)) * 0x9e3779b97f4a7c15
	for _, r := range walkable {
		for _, v := range r {
			h ^= uint64(uint32(v)) + 0x9e3779b97f4a7c15 + (h << 6) + (h >> 2)
		}
	}
	return h
}

func pointInWalkableWithMargin(walkable [][4]int32, x, y, mx, my int32) bool {
	if len(walkable) == 0 {
		return x >= 0 && y >= 0
	}
	if !pointInWalkable(walkable, x, y) {
		return false
	}
	if mx <= 0 && my <= 0 {
		return true
	}
	offsets := [][2]int32{
		{-mx, 0}, {mx, 0}, {0, -my}, {0, my},
		{-mx, -my}, {mx, -my}, {-mx, my}, {mx, my},
	}
	for _, off := range offsets {
		if !pointInWalkable(walkable, x+off[0], y+off[1]) {
			return false
		}
	}
	return true
}

func segmentInsideWalkableWithMargin(walkable [][4]int32, x0, y0, x1, y1, mx, my int32) bool {
	if len(walkable) == 0 {
		return true
	}
	dx := float64(x1 - x0)
	dy := float64(y1 - y0)
	dist := math.Hypot(dx, dy)
	steps := int(dist / 12.0)
	if steps < 2 {
		steps = 2
	}
	for s := 0; s <= steps; s++ {
		t := float64(s) / float64(steps)
		px := int32(math.Round(float64(x0) + dx*t))
		py := int32(math.Round(float64(y0) + dy*t))
		if !pointInWalkableWithMargin(walkable, px, py, mx, my) {
			return false
		}
	}
	return true
}

func buildTownNavGrid(walkable [][4]int32) *townNavGrid {
	if len(walkable) == 0 {
		return nil
	}
	minX := int32(1 << 30)
	minY := int32(1 << 30)
	maxX := int32(-1 << 30)
	maxY := int32(-1 << 30)
	hasNarrow := false
	for _, r := range walkable {
		if r[2] <= 0 || r[3] <= 0 {
			continue
		}
		if r[0] < minX {
			minX = r[0]
		}
		if r[1] < minY {
			minY = r[1]
		}
		if r[0]+r[2] > maxX {
			maxX = r[0] + r[2]
		}
		if r[1]+r[3] > maxY {
			maxY = r[1] + r[3]
		}
		if r[2] < 32 || r[3] < 24 {
			hasNarrow = true
		}
	}
	if minX >= maxX || minY >= maxY {
		return nil
	}

	cellW := int32(20)
	cellH := int32(16)
	spanW := maxX - minX
	spanH := maxY - minY
	for ((spanW/cellW + 3) * (spanH/cellH + 3)) > 16000 {
		cellW += 4
		cellH += 3
	}

	// Add a 1-cell non-walkable border around the map bounds so outer wall edges compute clearance=1.
	originX := minX - cellW
	originY := minY - cellH
	cols := int(spanW/cellW) + 3
	rows := int(spanH/cellH) + 3
	total := cols * rows

	g := &townNavGrid{
		fingerprint: walkableFingerprint(walkable),
		minX:        originX,
		minY:        originY,
		cellW:       cellW,
		cellH:       cellH,
		cols:        cols,
		rows:        rows,
		walk:        make([]bool, total),
		clearance:   make([]uint8, total),
		comp:        make([]int32, total),
	}

	for gy := 0; gy < rows; gy++ {
		wy := g.cellCenterY(gy)
		for gx := 0; gx < cols; gx++ {
			wx := g.cellCenterX(gx)
			idx := gy*cols + gx
			if pointInWalkableWithMargin(walkable, wx, wy, 10, 7) {
				g.walk[idx] = true
			} else if hasNarrow && pointInWalkableWithMargin(walkable, wx, wy, 3, 3) {
				// Keep narrow corridors/bridges connected.
				for _, r := range walkable {
					if r[2] > 0 && r[3] > 0 && (r[2] < 32 || r[3] < 24) &&
						wx >= r[0] && wx <= r[0]+r[2] && wy >= r[1] && wy <= r[1]+r[3] {
						g.walk[idx] = true
						break
					}
				}
			}
		}
	}
	// Guarantee each valid walkable rect has at least its midpoint cell marked walkable.
	for _, r := range walkable {
		if r[2] <= 0 || r[3] <= 0 {
			continue
		}
		gx, gy := g.worldToCell(r[0]+r[2]/2, r[1]+r[3]/2)
		if pointInWalkable(walkable, g.cellCenterX(gx), g.cellCenterY(gy)) {
			g.walk[gy*cols+gx] = true
		}
	}

	// Multi-source BFS from all blocked cells to compute wall clearance distance.
	dist := make([]int32, total)
	queue := make([]int, 0, total/4)
	for i := 0; i < total; i++ {
		if !g.walk[i] {
			dist[i] = 0
			g.clearance[i] = 0
			queue = append(queue, i)
		} else {
			dist[i] = -1
		}
	}
	dirs8 := [8][2]int{{1, 0}, {-1, 0}, {0, 1}, {0, -1}, {1, 1}, {1, -1}, {-1, 1}, {-1, -1}}
	for head := 0; head < len(queue); head++ {
		cur := queue[head]
		cx := cur % cols
		cy := cur / cols
		nd := dist[cur] + 1
		for _, d := range dirs8 {
			nx, ny := cx+d[0], cy+d[1]
			if nx < 0 || nx >= cols || ny < 0 || ny >= rows {
				continue
			}
			ni := ny*cols + nx
			if dist[ni] != -1 {
				continue
			}
			dist[ni] = nd
			if nd > 255 {
				g.clearance[ni] = 255
			} else {
				g.clearance[ni] = uint8(nd)
			}
			queue = append(queue, ni)
		}
	}

	// Label connected components using 4-connectivity + safe 8-connectivity (no corner cutting).
	var nextComp int32 = 1
	cQueue := make([]int, 0, 256)
	for start := 0; start < total; start++ {
		if !g.walk[start] || g.comp[start] != 0 {
			continue
		}
		g.comp[start] = nextComp
		cQueue = cQueue[:0]
		cQueue = append(cQueue, start)
		for head := 0; head < len(cQueue); head++ {
			cur := cQueue[head]
			cx := cur % cols
			cy := cur / cols
			for _, d := range dirs8 {
				nx, ny := cx+d[0], cy+d[1]
				if nx < 0 || nx >= cols || ny < 0 || ny >= rows {
					continue
				}
				ni := ny*cols + nx
				if !g.walk[ni] || g.comp[ni] != 0 {
					continue
				}
				if d[0] != 0 && d[1] != 0 {
					if !g.walk[cy*cols+nx] || !g.walk[ny*cols+cx] {
						continue
					}
				}
				g.comp[ni] = nextComp
				cQueue = append(cQueue, ni)
			}
		}
		nextComp++
	}
	return g
}

func (g *townNavGrid) worldToCell(x, y int32) (int, int) {
	gx := int((x - g.minX) / g.cellW)
	gy := int((y - g.minY) / g.cellH)
	if gx < 0 {
		gx = 0
	} else if gx >= g.cols {
		gx = g.cols - 1
	}
	if gy < 0 {
		gy = 0
	} else if gy >= g.rows {
		gy = g.rows - 1
	}
	return gx, gy
}

func (g *townNavGrid) cellCenterX(gx int) int32 {
	return g.minX + int32(gx)*g.cellW + g.cellW/2
}

func (g *townNavGrid) cellCenterY(gy int) int32 {
	return g.minY + int32(gy)*g.cellH + g.cellH/2
}

func (g *townNavGrid) nearestWalkableCell(x, y int32, reqComp int32) (int, int, bool) {
	if g == nil || g.cols == 0 || g.rows == 0 {
		return 0, 0, false
	}
	sgx, sgy := g.worldToCell(x, y)
	sIdx := sgy*g.cols + sgx
	if g.walk[sIdx] && (reqComp <= 0 || g.comp[sIdx] == reqComp) {
		return sgx, sgy, true
	}
	bestIdx := -1
	bestDist := int64(1 << 62)
	for gy := 0; gy < g.rows; gy++ {
		wy := g.cellCenterY(gy)
		dy := int64(wy - y)
		for gx := 0; gx < g.cols; gx++ {
			idx := gy*g.cols + gx
			if !g.walk[idx] || (reqComp > 0 && g.comp[idx] != reqComp) {
				continue
			}
			wx := g.cellCenterX(gx)
			dx := int64(wx - x)
			d := dx*dx + dy*dy
			// Slightly prefer interior cells when snapping from a wall edge.
			if g.clearance[idx] >= 2 {
				d -= 64
			}
			if d < bestDist {
				bestDist = d
				bestIdx = idx
			}
		}
	}
	if bestIdx < 0 {
		return 0, 0, false
	}
	return bestIdx % g.cols, bestIdx / g.cols, true
}

type astarNode struct {
	idx int
	f   float64
}

type astarHeap []astarNode

func (h astarHeap) Len() int           { return len(h) }
func (h astarHeap) Less(i, j int) bool { return h[i].f < h[j].f }
func (h astarHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *astarHeap) Push(x any)        { *h = append(*h, x.(astarNode)) }
func (h *astarHeap) Pop() any {
	old := *h
	n := len(old)
	v := old[n-1]
	*h = old[:n-1]
	return v
}

func decomposeHumanLeg(walkable [][4]int32, x0, y0, x1, y1 int32, mx, my int32, rng *rand.Rand) [][2]uint16 {
	if x0 == x1 && y0 == y1 {
		return nil
	}
	dx := x1 - x0
	dy := y1 - y0
	absDX := dx
	if absDX < 0 {
		absDX = -absDX
	}
	absDY := dy
	if absDY < 0 {
		absDY = -absDY
	}
	if absDX > 44 && absDY > 18 && absDX > 2*absDY+16 {
		signX := int32(1)
		if dx < 0 {
			signX = -1
		}
		diagSpan := 2 * absDY
		var bx, by int32
		if rng != nil && rng.Intn(2) == 0 {
			bx = x0 + signX*diagSpan
			by = y1
		} else {
			bx = x1 - signX*diagSpan
			by = y0
		}
		cbx, cby := clampPointToWalkable(walkable, bx, by, nil)
		if (int32(cbx) != x0 || int32(cby) != y0) && (int32(cbx) != x1 || int32(cby) != y1) &&
			segmentInsideWalkableWithMargin(walkable, x0, y0, int32(cbx), int32(cby), mx, my) &&
			segmentInsideWalkableWithMargin(walkable, int32(cbx), int32(cby), x1, y1, mx, my) {
			return [][2]uint16{{cbx, cby}, {uint16(x1), uint16(y1)}}
		}
	}
	return [][2]uint16{{uint16(x1), uint16(y1)}}
}

func planWalkablePathWithGrid(g *townNavGrid, walkable [][4]int32, sx, sy, tx, ty uint16, rng *rand.Rand) [][2]uint16 {
	tx, ty = clampPointToWalkable(walkable, int32(tx), int32(ty), nil)
	if sx == tx && sy == ty {
		return nil
	}

	// Fast path: clean direct line of sight with safe wall clearance.
	if segmentInsideWalkableWithMargin(walkable, int32(sx), int32(sy), int32(tx), int32(ty), 12, 8) {
		return decomposeHumanLeg(walkable, int32(sx), int32(sy), int32(tx), int32(ty), 12, 8, rng)
	}

	if len(walkable) == 0 {
		return [][2]uint16{{tx, ty}}
	}
	if g == nil {
		g = buildTownNavGrid(walkable)
	}
	if g == nil {
		return [][2]uint16{{tx, ty}}
	}

	sgx, sgy, sok := g.nearestWalkableCell(int32(sx), int32(sy), -1)
	if !sok {
		return [][2]uint16{{tx, ty}}
	}
	sIdx := sgy*g.cols + sgx
	tgx, tgy, tok := g.nearestWalkableCell(int32(tx), int32(ty), g.comp[sIdx])
	if !tok {
		return nil
	}
	tIdx := tgy*g.cols + tgx
	if g.cellCenterX(tgx) != int32(tx) || g.cellCenterY(tgy) != int32(ty) {
		// If requested target sits in a disconnected island, end cleanly inside the reachable cell.
		if !pointInWalkable(walkable, int32(tx), int32(ty)) || g.comp[sIdx] != g.comp[tIdx] {
			cx, cy := g.cellCenterX(tgx), g.cellCenterY(tgy)
			if cx >= 0 && cy >= 0 {
				tx, ty = uint16(cx), uint16(cy)
			}
		}
	}

	total := g.cols * g.rows
	gScore := make([]float64, total)
	parent := make([]int, total)
	closed := make([]bool, total)
	for i := 0; i < total; i++ {
		gScore[i] = math.Inf(1)
		parent[i] = -1
	}

	octile := func(ax, ay, bx, by int) float64 {
		dx := math.Abs(float64(ax - bx))
		dy := math.Abs(float64(ay - by))
		if dx < dy {
			return 1.85*dx + 1.6*(dy-dx)
		}
		return 1.85*dy + 1.0*(dx-dy)
	}

	gScore[sIdx] = 0
	parent[sIdx] = sIdx
	pq := &astarHeap{{idx: sIdx, f: octile(sgx, sgy, tgx, tgy)}}
	heap.Init(pq)

	dirs := [8][3]int{
		{1, 0, 0}, {-1, 0, 0}, {0, 1, 1}, {0, -1, 1},
		{1, 1, 2}, {1, -1, 2}, {-1, 1, 2}, {-1, -1, 2},
	}
	found := sIdx == tIdx
	for pq.Len() > 0 && !found {
		cur := heap.Pop(pq).(astarNode).idx
		if closed[cur] {
			continue
		}
		closed[cur] = true
		if cur == tIdx {
			found = true
			break
		}
		cx := cur % g.cols
		cy := cur / g.cols
		for _, d := range dirs {
			nx, ny := cx+d[0], cy+d[1]
			if nx < 0 || nx >= g.cols || ny < 0 || ny >= g.rows {
				continue
			}
			ni := ny*g.cols + nx
			if !g.walk[ni] || closed[ni] {
				continue
			}
			// Forbid cutting diagonally around a blocked corner cell.
			if d[2] == 2 {
				if !g.walk[cy*g.cols+nx] || !g.walk[ny*g.cols+cx] {
					continue
				}
			}
			stepCost := 1.0
			switch d[2] {
			case 1:
				stepCost = 1.6
			case 2:
				stepCost = 1.85
			}
			if g.clearance[ni] <= 1 {
				stepCost += 2.4
			} else if g.clearance[ni] == 2 {
				stepCost += 0.6
			}
			ng := gScore[cur] + stepCost
			if ng < gScore[ni] {
				gScore[ni] = ng
				parent[ni] = cur
				heap.Push(pq, astarNode{idx: ni, f: ng + octile(nx, ny, tgx, tgy)})
			}
		}
	}

	if !found {
		startRectIdx, _, _ := nearestWalkableRectIndex(walkable, int32(sx), int32(sy))
		if startRectIdx >= 0 {
			_, cx, cy := pointDistSqToRect(walkable[startRectIdx], int32(tx), int32(ty))
			if uint16(cx) == sx && uint16(cy) == sy {
				return nil
			}
			return [][2]uint16{{uint16(cx), uint16(cy)}}
		}
		return nil
	}

	var rawPts [][2]int32
	for cur := tIdx; cur != sIdx; cur = parent[cur] {
		cx, cy := cur%g.cols, cur/g.cols
		rawPts = append(rawPts, [2]int32{g.cellCenterX(cx), g.cellCenterY(cy)})
	}
	rawPts = append(rawPts, [2]int32{int32(sx), int32(sy)})
	for i, j := 0, len(rawPts)-1; i < j; i, j = i+1, j-1 {
		rawPts[i], rawPts[j] = rawPts[j], rawPts[i]
	}
	// Replace final cell center with clamped target if reachable inside walkable.
	if segmentInsideWalkable(walkable, rawPts[len(rawPts)-1][0], rawPts[len(rawPts)-1][1], int32(tx), int32(ty)) {
		rawPts[len(rawPts)-1] = [2]int32{int32(tx), int32(ty)}
	}

	// Clearance-safe string-pulling (LOS smoothing) over raw A* chain.
	var anchors [][2]int32
	curIdx := 0
	for curIdx < len(rawPts)-1 {
		ax, ay := rawPts[curIdx][0], rawPts[curIdx][1]
		bestNext := curIdx + 1
		for cand := len(rawPts) - 1; cand > curIdx+1; cand-- {
			bx, by := rawPts[cand][0], rawPts[cand][1]
			if segmentInsideWalkableWithMargin(walkable, ax, ay, bx, by, 10, 7) {
				bestNext = cand
				break
			}
		}
		if bestNext == curIdx+1 {
			// If even 1-step margin fails near a tight boundary, check safe walkable segment.
			for cand := len(rawPts) - 1; cand > curIdx+1; cand-- {
				bx, by := rawPts[cand][0], rawPts[cand][1]
				if segmentInsideWalkableWithMargin(walkable, ax, ay, bx, by, 4, 4) {
					bestNext = cand
					break
				}
			}
		}
		anchors = append(anchors, rawPts[bestNext])
		curIdx = bestNext
	}
	if len(anchors) == 0 {
		return nil
	}

	// Expand smoothed legs with human-like 2:1 diagonal bends where safe.
	var finalPts [][2]uint16
	prevX, prevY := int32(sx), int32(sy)
	for _, a := range anchors {
		ax, ay := clampPointToWalkable(walkable, a[0], a[1], nil)
		legs := decomposeHumanLeg(walkable, prevX, prevY, int32(ax), int32(ay), 10, 7, rng)
		for _, leg := range legs {
			if len(finalPts) == 0 || finalPts[len(finalPts)-1] != leg {
				if leg[0] != sx || leg[1] != sy {
					finalPts = append(finalPts, leg)
				}
			}
		}
		prevX, prevY = int32(ax), int32(ay)
	}
	return finalPts
}

func findInteriorEscapePoint(g *townNavGrid, walkable [][4]int32, x, y uint16) (uint16, uint16, bool) {
	if len(walkable) == 0 {
		return x, y, false
	}
	if g == nil {
		g = buildTownNavGrid(walkable)
	}
	if g == nil {
		return x, y, false
	}
	sgx, sgy, ok := g.nearestWalkableCell(int32(x), int32(y), -1)
	if !ok {
		return x, y, false
	}
	sComp := g.comp[sgy*g.cols+sgx]
	bestX, bestY := int32(x), int32(y)
	bestScore := float64(1 << 30)
	found := false
	for dy := -8; dy <= 8; dy++ {
		gy := sgy + dy
		if gy < 0 || gy >= g.rows {
			continue
		}
		for dx := -8; dx <= 8; dx++ {
			gx := sgx + dx
			if gx < 0 || gx >= g.cols {
				continue
			}
			idx := gy*g.cols + gx
			if !g.walk[idx] || g.comp[idx] != sComp || g.clearance[idx] < 2 {
				continue
			}
			wx, wy := g.cellCenterX(gx), g.cellCenterY(gy)
			dist := math.Hypot(float64(wx-int32(x)), float64(wy-int32(y)))
			if dist < 18 {
				continue
			}
			clrBonus := 0.0
			if g.clearance[idx] >= 3 {
				clrBonus = 24.0
			}
			score := dist - clrBonus
			if score < bestScore {
				bestScore = score
				bestX, bestY = wx, wy
				found = true
			}
		}
	}
	if !found {
		return x, y, false
	}
	return uint16(bestX), uint16(bestY), true
}
