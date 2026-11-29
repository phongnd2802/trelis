package repository

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/google/uuid"

	"github.com/phongnd2802/trelis/internal/db"
	"github.com/phongnd2802/trelis/internal/db/dbtest"
	"github.com/phongnd2802/trelis/internal/db/sqlc"
	"github.com/phongnd2802/trelis/internal/types"
)

// figureRow builds one Figure of doc with seq and the metadata a test reads
// back.
func figureRow(doc *types.Document, seq int) *types.Figure {
	width, height := 12, 34
	return &types.Figure{
		ID:        uuid.NewSHA1(doc.UploadID, []byte{byte(seq)}),
		UploadID:  doc.UploadID,
		Seq:       seq,
		MediaType: "image/png",
		ObjectKey: fmt.Sprintf("documents/%s/%s/figures/%d.png", doc.ID, doc.UploadID, seq),
		Alt:       "chart",
		Section:   "Results",
		SizeBytes: 4096,
		Width:     &width,
		Height:    &height,
	}
}

func TestReplaceFiguresReplacesTheDocumentsFigures(t *testing.T) {
	ctx := context.Background()
	store := db.NewStore(dbtest.Migrated(t))
	owner, err := store.Querier(ctx).CreatePrincipal(ctx, sqlc.CreatePrincipalParams{Name: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	doc := document(t, store, owner.ID)
	repo := NewFigureRepository(store)
	first, second := figureRow(doc, 1), figureRow(doc, 2)

	replace := func(figures ...*types.Figure) {
		t.Helper()
		if err := store.ExecTx(ctx, func(ctx context.Context) error {
			return repo.ReplaceFigures(ctx, doc.ID, doc.UploadID, figures)
		}); err != nil {
			t.Fatalf("ReplaceFigures: %v", err)
		}
	}
	replace(first, second)

	got, err := repo.GetFigure(ctx, doc.ID, first.ID)
	if err != nil {
		t.Fatalf("GetFigure: %v", err)
	}
	if got.ID != first.ID || got.DocumentID != doc.ID || got.UploadID != doc.UploadID ||
		got.Seq != 1 || got.MediaType != "image/png" || got.ObjectKey != first.ObjectKey ||
		got.Alt != "chart" || got.Section != "Results" || got.SizeBytes != 4096 ||
		got.Width == nil || *got.Width != 12 || got.Height == nil || *got.Height != 34 {
		t.Errorf("stored Figure = %+v, want the fields ReplaceFigures was given", got)
	}

	// A second replace drops the first run's rows, so a retried parse leaves
	// one set, not two.
	replace(second)
	if _, err := repo.GetFigure(ctx, doc.ID, first.ID); !errors.Is(err, ErrFigureNotFound) {
		t.Errorf("GetFigure after replacing = %v, want ErrFigureNotFound for the dropped row", err)
	}
	if _, err := repo.GetFigure(ctx, doc.ID, second.ID); err != nil {
		t.Errorf("GetFigure of the replacement = %v, want the kept Figure", err)
	}
}

func TestAFigureOfASupersededUploadIsNotFound(t *testing.T) {
	ctx := context.Background()
	store := db.NewStore(dbtest.Migrated(t))
	owner, err := store.Querier(ctx).CreatePrincipal(ctx, sqlc.CreatePrincipalParams{Name: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	doc := document(t, store, owner.ID)
	repo := NewFigureRepository(store)
	stale := figureRow(doc, 1)
	stale.UploadID = uuid.New()
	if err := store.ExecTx(ctx, func(ctx context.Context) error {
		return repo.ReplaceFigures(ctx, doc.ID, stale.UploadID, []*types.Figure{stale})
	}); err != nil {
		t.Fatalf("ReplaceFigures: %v", err)
	}

	if _, err := repo.GetFigure(ctx, doc.ID, stale.ID); !errors.Is(err, ErrFigureNotFound) {
		t.Errorf("GetFigure of a superseded upload = %v, want ErrFigureNotFound", err)
	}
}

func TestAForgedDocumentAndFigurePairIsNotFound(t *testing.T) {
	ctx := context.Background()
	store := db.NewStore(dbtest.Migrated(t))
	owner, err := store.Querier(ctx).CreatePrincipal(ctx, sqlc.CreatePrincipalParams{Name: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	first, second := document(t, store, owner.ID), document(t, store, owner.ID)
	repo := NewFigureRepository(store)
	figure := figureRow(second, 1)
	if err := store.ExecTx(ctx, func(ctx context.Context) error {
		return repo.ReplaceFigures(ctx, second.ID, second.UploadID, []*types.Figure{figure})
	}); err != nil {
		t.Fatalf("ReplaceFigures: %v", err)
	}

	// The Figure belongs to second, so asking for it under first is a miss
	// even though both IDs exist.
	if _, err := repo.GetFigure(ctx, first.ID, figure.ID); !errors.Is(err, ErrFigureNotFound) {
		t.Errorf("GetFigure of another Document's Figure = %v, want ErrFigureNotFound", err)
	}
}

func TestDeletingADocumentCascadesToItsFigures(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.Migrated(t)
	store := db.NewStore(pool)
	owner, err := store.Querier(ctx).CreatePrincipal(ctx, sqlc.CreatePrincipalParams{Name: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	doc := document(t, store, owner.ID)
	repo := NewFigureRepository(store)
	if err := store.ExecTx(ctx, func(ctx context.Context) error {
		return repo.ReplaceFigures(ctx, doc.ID, doc.UploadID, []*types.Figure{figureRow(doc, 1)})
	}); err != nil {
		t.Fatalf("ReplaceFigures: %v", err)
	}

	if _, err := NewDocumentRepository(store).DeleteDocument(ctx, doc.ID); err != nil {
		t.Fatalf("DeleteDocument: %v", err)
	}
	var rows int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM figures WHERE document_id = $1", doc.ID).Scan(&rows); err != nil {
		t.Fatalf("count figures: %v", err)
	}
	if rows != 0 {
		t.Errorf("figures holds %d rows for the deleted Document, want 0 by cascade", rows)
	}
}
