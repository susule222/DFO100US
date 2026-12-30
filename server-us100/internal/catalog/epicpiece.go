package catalog

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
)

// EpicPieceSource describes the PVF source metadata for epicpiece.generated.json.
type EpicPieceSource struct {
	Path        string `json:"path"`
	PieceCount  int    `json:"piece_count"`
	RecipeCount int    `json:"recipe_count"`
}

// EpicPiecePair maps an Epic equipment template ID to its Epic Piece material ID.
type EpicPiecePair struct {
	EpicID  uint32 `json:"epic_id"`
	PieceID uint32 `json:"piece_id"`
}

// EpicPieceMaterial is one input material requirement for an Epic Dictionary craft recipe.
type EpicPieceMaterial struct {
	ID     uint32 `json:"id"`
	Amount uint32 `json:"amount"`
}

// EpicPieceRecipe describes the PVF recipe to craft an Epic equipment item from
// Epic Pieces, Legendary Souls (10099775), and Epic Souls (10158124).
type EpicPieceRecipe struct {
	EpicID    uint32              `json:"epic_id"`
	Materials []EpicPieceMaterial `json:"materials"`
}

// EpicPieceCatalog holds all PVF-backed data from etc/epicpieceinfo.etc.
type EpicPieceCatalog struct {
	Source  EpicPieceSource   `json:"source"`
	Pieces  []EpicPiecePair   `json:"pieces"`
	Recipes []EpicPieceRecipe `json:"recipes"`

	EpicToPiece map[uint32]uint32          `json:"-"`
	PieceToEpic map[uint32]uint32          `json:"-"`
	RecipeByID  map[uint32]EpicPieceRecipe `json:"-"`
	AllPieces   []uint32                   `json:"-"`
}

// LoadEpicPieceCatalog loads and indexes epicpiece.generated.json.
func LoadEpicPieceCatalog(path string) (*EpicPieceCatalog, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var cat EpicPieceCatalog
	if err := json.Unmarshal(raw, &cat); err != nil {
		return nil, fmt.Errorf("parse epic piece catalog %s: %w", path, err)
	}
	cat.BuildIndex()
	return &cat, nil
}

// LoadEpicPieceCatalogBestEffort resolves epicpiece.generated.json next to
// questsPath or under configs/us100/, returning nil if unavailable.
func LoadEpicPieceCatalogBestEffort(questsPath string) *EpicPieceCatalog {
	candidates := []string{}
	if questsPath != "" {
		candidates = append(candidates, filepath.Join(filepath.Dir(questsPath), "epicpiece.generated.json"))
	}
	candidates = append(candidates,
		filepath.Join("configs", "us100", "epicpiece.generated.json"),
		filepath.Join("server-us100", "configs", "us100", "epicpiece.generated.json"),
	)
	for _, p := range candidates {
		if cat, err := LoadEpicPieceCatalog(p); err == nil {
			return cat
		}
	}
	return nil
}

// BuildIndex populates the fast lookup maps and sorted AllPieces slice.
func (c *EpicPieceCatalog) BuildIndex() {
	if c == nil {
		return
	}
	c.EpicToPiece = make(map[uint32]uint32, len(c.Pieces))
	c.PieceToEpic = make(map[uint32]uint32, len(c.Pieces))
	c.AllPieces = make([]uint32, 0, len(c.Pieces))
	seen := make(map[uint32]bool, len(c.Pieces))
	for _, p := range c.Pieces {
		if p.EpicID == 0 || p.PieceID == 0 {
			continue
		}
		c.EpicToPiece[p.EpicID] = p.PieceID
		if !seen[p.PieceID] {
			seen[p.PieceID] = true
			c.PieceToEpic[p.PieceID] = p.EpicID
			c.AllPieces = append(c.AllPieces, p.PieceID)
		}
	}
	sort.Slice(c.AllPieces, func(i, j int) bool { return c.AllPieces[i] < c.AllPieces[j] })

	c.RecipeByID = make(map[uint32]EpicPieceRecipe, len(c.Recipes))
	for _, r := range c.Recipes {
		if r.EpicID == 0 || len(r.Materials) == 0 {
			continue
		}
		c.RecipeByID[r.EpicID] = r
	}
}

func (c *EpicPieceCatalog) ensureIndex() {
	if c != nil && c.EpicToPiece == nil {
		c.BuildIndex()
	}
}

// IsEpicPiece reports whether id is a valid Epic Piece material template ID.
func (c *EpicPieceCatalog) IsEpicPiece(id uint32) bool {
	if c == nil || id == 0 {
		return false
	}
	c.ensureIndex()
	_, ok := c.PieceToEpic[id]
	return ok
}

// PieceForEpic returns the Epic Piece material ID associated with epicID.
func (c *EpicPieceCatalog) PieceForEpic(epicID uint32) (uint32, bool) {
	if c == nil || epicID == 0 {
		return 0, false
	}
	c.ensureIndex()
	pid, ok := c.EpicToPiece[epicID]
	return pid, ok
}

// EpicForPiece returns the Epic equipment template ID associated with pieceID.
func (c *EpicPieceCatalog) EpicForPiece(pieceID uint32) (uint32, bool) {
	if c == nil || pieceID == 0 {
		return 0, false
	}
	c.ensureIndex()
	eid, ok := c.PieceToEpic[pieceID]
	return eid, ok
}

// RecipeForEpic returns the Epic Dictionary craft recipe for epicID.
func (c *EpicPieceCatalog) RecipeForEpic(epicID uint32) (EpicPieceRecipe, bool) {
	if c == nil || epicID == 0 {
		return EpicPieceRecipe{}, false
	}
	c.ensureIndex()
	r, ok := c.RecipeByID[epicID]
	return r, ok
}
