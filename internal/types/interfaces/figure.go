package interfaces

import (
	"context"

	"github.com/google/uuid"

	"github.com/phongnd2802/trelis/internal/types"
)

// FigureRepository persists the Figures taken out of a Document.
type FigureRepository interface {
	// ReplaceFigures deletes every Figure of documentID and inserts figures
	// for uploadID. It starts no transaction: the parse activity runs it in
	// the same transaction that commits the Chunks, so a failed insert leaves
	// the previous set in place and a retried parse never duplicates rows.
	ReplaceFigures(ctx context.Context, documentID, uploadID uuid.UUID, figures []*types.Figure) error
	// GetFigure returns the Figure when it belongs to documentID and is from
	// the Document's current upload. A Figure of a superseded upload, one of
	// another Document and an unknown ID are all ErrFigureNotFound; the
	// caller checks the Access List before this.
	GetFigure(ctx context.Context, documentID, figureID uuid.UUID) (*types.Figure, error)
}
