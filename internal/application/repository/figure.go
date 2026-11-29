package repository

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/phongnd2802/trelis/internal/db"
	"github.com/phongnd2802/trelis/internal/db/sqlc"
	"github.com/phongnd2802/trelis/internal/types"
	"github.com/phongnd2802/trelis/internal/types/interfaces"
)

// ErrFigureNotFound means no Figure matched, or it belongs to another
// Document or an upload the Document no longer points at.
var ErrFigureNotFound = errors.New("figure not found")

type figureRepository struct {
	store db.Store
}

// NewFigureRepository returns a FigureRepository on store.
func NewFigureRepository(store db.Store) interfaces.FigureRepository {
	return &figureRepository{store: store}
}

// ReplaceFigures deletes every Figure of documentID and inserts figures for
// uploadID in slice order. It starts no transaction of its own: call it inside
// the service's ExecTx so a failed insert leaves the previous set in place.
// Deleting by Document, not by upload, drops the rows of an upload the
// Document no longer points at in the same step.
func (r *figureRepository) ReplaceFigures(ctx context.Context, documentID, uploadID uuid.UUID, figures []*types.Figure) error {
	q := r.store.Querier(ctx)
	if err := q.DeleteFiguresByDocument(ctx, documentID); err != nil {
		return fmt.Errorf("delete figures of document %s: %w", documentID, err)
	}
	for _, figure := range figures {
		err := q.InsertFigure(ctx, sqlc.InsertFigureParams{
			ID:         figure.ID,
			DocumentID: documentID,
			UploadID:   uploadID,
			Seq:        int32(figure.Seq),
			MediaType:  figure.MediaType,
			ObjectKey:  figure.ObjectKey,
			Alt:        figure.Alt,
			Section:    figure.Section,
			SizeBytes:  figure.SizeBytes,
			Width:      nullableInt4(figure.Width),
			Height:     nullableInt4(figure.Height),
		})
		if err != nil {
			return fmt.Errorf("insert figure %d of document %s: %w", figure.Seq, documentID, err)
		}
	}
	return nil
}

// GetFigure returns the Figure when it belongs to documentID and to the
// Document's current upload. The join on documents.upload_id is part of the
// query, so a Figure of a replaced upload and an unknown one are the same
// ErrFigureNotFound.
func (r *figureRepository) GetFigure(ctx context.Context, documentID, figureID uuid.UUID) (*types.Figure, error) {
	row, err := r.store.Querier(ctx).GetCurrentUploadFigure(ctx, sqlc.GetCurrentUploadFigureParams{
		ID:         figureID,
		DocumentID: documentID,
	})
	if errors.Is(err, db.ErrNotFound) {
		return nil, ErrFigureNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("figure %s of document %s: %w", figureID, documentID, err)
	}
	return &types.Figure{
		ID:         row.ID,
		DocumentID: row.DocumentID,
		UploadID:   row.UploadID,
		Seq:        int(row.Seq),
		MediaType:  row.MediaType,
		ObjectKey:  row.ObjectKey,
		Alt:        row.Alt,
		Section:    row.Section,
		SizeBytes:  row.SizeBytes,
		Width:      intPointer(row.Width),
		Height:     intPointer(row.Height),
		CreatedAt:  row.CreatedAt,
	}, nil
}

// nullableInt4 maps an optional dimension to the nullable column.
func nullableInt4(value *int) pgtype.Int4 {
	if value == nil {
		return pgtype.Int4{}
	}
	return pgtype.Int4{Int32: int32(*value), Valid: true}
}

// intPointer maps a nullable dimension to the optional field; NULL stays nil.
func intPointer(value pgtype.Int4) *int {
	if !value.Valid {
		return nil
	}
	n := int(value.Int32)
	return &n
}
