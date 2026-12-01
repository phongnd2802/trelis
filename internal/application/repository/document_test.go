package repository

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/phongnd2802/trelis/internal/db"
	"github.com/phongnd2802/trelis/internal/db/dbtest"
	"github.com/phongnd2802/trelis/internal/db/sqlc"
	"github.com/phongnd2802/trelis/internal/types"
)

// sortedIDs returns ids in UUID-string order, the order
// ListReadableDocumentIDs promises.
func sortedIDs(ids []uuid.UUID) []uuid.UUID {
	out := slices.Clone(ids)
	slices.SortFunc(out, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
	return out
}

func TestListReadableDocumentIDsReturnsOnlyCompletedReadableDocuments(t *testing.T) {
	s, ids := seeded(t)
	ctx := context.Background()
	docs := NewDocumentRepository(s)

	ownCompleted := document(t, s, ids["alice"])
	ownProcessing := document(t, s, ids["alice"])
	ownFailed := document(t, s, ids["alice"])
	sharedWithAlice := documentGranted(t, s, ids["bob"], types.AccessGrants{PrincipalIDs: []uuid.UUID{ids["alice"]}})
	bobPrivate := document(t, s, ids["bob"])

	for doc, status := range map[*types.Document]string{
		ownCompleted:    types.ParseStatusCompleted,
		ownProcessing:   types.ParseStatusProcessing,
		ownFailed:       types.ParseStatusFailed,
		sharedWithAlice: types.ParseStatusCompleted,
		bobPrivate:      types.ParseStatusCompleted,
	} {
		if err := docs.SetParseStatus(ctx, doc.ID, status, ""); err != nil {
			t.Fatalf("SetParseStatus(%s): %v", status, err)
		}
	}

	got, err := docs.ListReadableDocumentIDs(ctx, ids["alice"])
	if err != nil {
		t.Fatalf("ListReadableDocumentIDs(alice): %v", err)
	}
	want := sortedIDs([]uuid.UUID{ownCompleted.ID, sharedWithAlice.ID})
	if !slices.Equal(got, want) {
		t.Errorf("alice's IDs = %v, want %v (completed and readable only)", got, want)
	}

	got, err = docs.ListReadableDocumentIDs(ctx, ids["bob"])
	if err != nil {
		t.Fatalf("ListReadableDocumentIDs(bob): %v", err)
	}
	want = sortedIDs([]uuid.UUID{sharedWithAlice.ID, bobPrivate.ID})
	if !slices.Equal(got, want) {
		t.Errorf("bob's IDs = %v, want %v", got, want)
	}
}

// TestEveryoneMakesADocumentReadableOnEveryReadPath covers every repository
// query that filters by readability, for a Principal on no Access List and
// one created after the Document, and that turning everyone off takes effect
// on the next call.
func TestEveryoneMakesADocumentReadableOnEveryReadPath(t *testing.T) {
	s, ids := seeded(t)
	ctx := context.Background()
	docs := NewDocumentRepository(s)
	doc := documentGranted(t, s, ids["alice"], types.AccessGrants{Everyone: true})
	if err := docs.SetParseStatus(ctx, doc.ID, types.ParseStatusCompleted, ""); err != nil {
		t.Fatal(err)
	}
	storedChunks := replaceChunks(t, s, doc, []chunkSeed{{content: "who won the 2024 election?"}})
	chunkID := storedChunks[0].ID

	carol, err := s.Querier(ctx).CreatePrincipal(ctx, sqlc.CreatePrincipalParams{Name: "carol"})
	if err != nil {
		t.Fatal(err)
	}
	readers := map[string]uuid.UUID{
		"bob, on no list":                 ids["bob"],
		"carol, created after the upload": carol.ID,
	}
	for name, principalID := range readers {
		readable, err := docs.GetReadableDocumentByID(ctx, principalID, doc.ID)
		if err != nil || readable.ID != doc.ID {
			t.Errorf("%s: GetReadableDocumentByID = %+v, %v; want the Document", name, readable, err)
		}

		page, total, err := docs.ListPagedReadableDocuments(ctx, principalID, &types.Pagination{Page: 1, PageSize: 10})
		if err != nil || total != 1 || len(page) != 1 || page[0].ID != doc.ID {
			t.Errorf("%s: list = %d total %d, %v; want the Document", name, len(page), total, err)
		}

		readableIDs, err := docs.ListReadableDocumentIDs(ctx, principalID)
		if err != nil || !slices.Contains(readableIDs, doc.ID) {
			t.Errorf("%s: ListReadableDocumentIDs = %v, %v; want it to include %s", name, readableIDs, err, doc.ID)
		}
		matches, err := NewChunkSearcher(s).SearchBM25(ctx, readableIDs, "election", 10)
		if err != nil || len(matches) != 1 || matches[0].Chunk.DocumentID != doc.ID {
			t.Errorf("%s: SearchBM25 over the readable IDs = %+v, %v; want the Document's Chunk", name, matches, err)
		}

		chunk, err := NewChunkReader(s).GetReadableChunk(ctx, principalID, chunkID)
		if err != nil || chunk.ID != chunkID {
			t.Errorf("%s: GetReadableChunk = %+v, %v; want the Chunk", name, chunk, err)
		}
		list, err := NewChunkReader(s).ListReadableDocumentChunks(ctx, principalID, doc.ID, 0, 10)
		if err != nil || len(list) != 1 || list[0].ID != chunkID {
			t.Errorf("%s: ListReadableDocumentChunks = %+v, %v; want the Chunk", name, list, err)
		}
	}

	// Turning everyone off is a replacement like any other: the next call on
	// every path is the not-found answer.
	if err := docs.ReplaceAccessList(ctx, doc.ID, types.AccessGrants{PrincipalIDs: []uuid.UUID{ids["alice"]}}); err != nil {
		t.Fatalf("ReplaceAccessList(everyone off): %v", err)
	}
	if list, err := docs.GetAccessList(ctx, doc.ID); err != nil || list.Everyone {
		t.Errorf("Access List after everyone off = %+v, %v; want everyone false", list, err)
	}
	for name, principalID := range readers {
		if _, err := docs.GetReadableDocumentByID(ctx, principalID, doc.ID); !errors.Is(err, ErrDocumentNotFound) {
			t.Errorf("%s: GetReadableDocumentByID after everyone off = %v, want ErrDocumentNotFound", name, err)
		}
		if page, total, err := docs.ListPagedReadableDocuments(ctx, principalID, &types.Pagination{}); err != nil ||
			total != 0 || len(page) != 0 {
			t.Errorf("%s: list after everyone off = %d total %d, %v; want nothing", name, len(page), total, err)
		}
		if readableIDs, err := docs.ListReadableDocumentIDs(ctx, principalID); err != nil || len(readableIDs) != 0 {
			t.Errorf("%s: ListReadableDocumentIDs after everyone off = %v, %v; want nothing", name, readableIDs, err)
		}
		if _, err := NewChunkReader(s).GetReadableChunk(ctx, principalID, chunkID); !errors.Is(err, ErrChunkNotFound) {
			t.Errorf("%s: GetReadableChunk after everyone off = %v, want ErrChunkNotFound", name, err)
		}
		if _, err := NewChunkReader(s).ListReadableDocumentChunks(ctx, principalID, doc.ID, 0, 10); !errors.Is(err, ErrDocumentNotFound) {
			t.Errorf("%s: ListReadableDocumentChunks after everyone off = %v, want ErrDocumentNotFound", name, err)
		}
	}
	if _, err := docs.GetReadableDocumentByID(ctx, ids["alice"], doc.ID); err != nil {
		t.Errorf("the owner after everyone off = %v, want the Document", err)
	}
}

func TestAnyRestrictedReportsWhetherAnyDocumentIsRestricted(t *testing.T) {
	s, ids := seeded(t)
	ctx := context.Background()
	docs := NewDocumentRepository(s)
	open := documentGranted(t, s, ids["alice"], types.AccessGrants{Everyone: true})
	openTwo := documentGranted(t, s, ids["alice"], types.AccessGrants{Everyone: true})
	restricted := document(t, s, ids["alice"])
	restrictedTwo := document(t, s, ids["alice"])
	deleted := document(t, s, ids["alice"])
	if _, err := docs.DeleteDocument(ctx, deleted.ID); err != nil {
		t.Fatalf("DeleteDocument: %v", err)
	}

	cases := []struct {
		name string
		ids  []uuid.UUID
		want bool
	}{
		{name: "one everyone", ids: []uuid.UUID{open.ID}, want: false},
		{name: "all everyone", ids: []uuid.UUID{open.ID, openTwo.ID}, want: false},
		{name: "one restricted", ids: []uuid.UUID{open.ID, restricted.ID}, want: true},
		{name: "all restricted", ids: []uuid.UUID{restricted.ID, restrictedTwo.ID}, want: true},
		{name: "open and unknown", ids: []uuid.UUID{open.ID, uuid.New()}, want: true},
		{name: "empty", ids: nil, want: false},
		{name: "unknown", ids: []uuid.UUID{uuid.New()}, want: true},
		{name: "deleted", ids: []uuid.UUID{deleted.ID}, want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := docs.AnyRestricted(ctx, tc.ids)
			if err != nil {
				t.Fatalf("AnyRestricted(%v): %v", tc.ids, err)
			}
			if got != tc.want {
				t.Errorf("AnyRestricted(%v) = %v, want %v", tc.ids, got, tc.want)
			}
		})
	}
}

func TestListPendingDocumentsReturnsOnlyPendingDocumentsWithTheirUpload(t *testing.T) {
	s, ids := seeded(t)
	ctx := context.Background()
	docs := NewDocumentRepository(s)

	pending := document(t, s, ids["alice"])
	for _, status := range []string{types.ParseStatusProcessing, types.ParseStatusCompleted, types.ParseStatusFailed} {
		doc := document(t, s, ids["alice"])
		if err := docs.SetParseStatus(ctx, doc.ID, status, ""); err != nil {
			t.Fatalf("SetParseStatus(%s): %v", status, err)
		}
	}

	got, err := docs.ListPendingDocuments(ctx)
	if err != nil {
		t.Fatalf("ListPendingDocuments: %v", err)
	}
	want := []types.PendingDocument{{
		DocumentID: pending.ID,
		UploadID:   pending.UploadID,
	}}
	if !slices.Equal(got, want) {
		t.Errorf("pending documents = %+v, want %+v", got, want)
	}
}

func TestListDocumentUploadsReturnsTheCurrentUploadAndStatusOfEachDocument(t *testing.T) {
	s, ids := seeded(t)
	ctx := context.Background()
	docs := NewDocumentRepository(s)
	aliceDoc, bobDoc := document(t, s, ids["alice"]), document(t, s, ids["bob"])
	if err := docs.SetParseStatus(ctx, bobDoc.ID, types.ParseStatusCompleted, ""); err != nil {
		t.Fatalf("SetParseStatus: %v", err)
	}

	got, err := docs.ListDocumentUploads(ctx, []uuid.UUID{aliceDoc.ID, bobDoc.ID, uuid.New()})
	if err != nil {
		t.Fatalf("ListDocumentUploads: %v", err)
	}
	want := map[uuid.UUID]types.DocumentUpload{
		aliceDoc.ID: {
			DocumentID:  aliceDoc.ID,
			UploadID:    aliceDoc.UploadID,
			ParseStatus: types.ParseStatusPending,
		},
		bobDoc.ID: {
			DocumentID:  bobDoc.ID,
			UploadID:    bobDoc.UploadID,
			ParseStatus: types.ParseStatusCompleted,
		},
	}
	if !maps.Equal(got, want) {
		t.Errorf("uploads = %+v, want %+v", got, want)
	}

	got, err = docs.ListDocumentUploads(ctx, nil)
	if err != nil || len(got) != 0 {
		t.Errorf("ListDocumentUploads(nil) = %v, %v; want an empty map and no error", got, err)
	}
}

func TestReplaceDocumentUploadAppliesOnlyWhileThePreviousUploadIsCurrent(t *testing.T) {
	s, ids := seeded(t)
	ctx := context.Background()
	docs := NewDocumentRepository(s)
	doc := document(t, s, ids["alice"])

	updated := *doc
	updated.UploadID = uuid.New()
	updated.Title = "v2.txt"
	updated.FileName = "v2.txt"
	updated.FileType = "txt"
	updated.FileSize = 2
	updated.FileHash = uuid.NewString()
	updated.ObjectKey = "documents/" + doc.ID.String() + "/" + updated.UploadID.String() + "/source"

	got, err := docs.ReplaceDocumentUpload(ctx, &updated, doc.UploadID)
	if err != nil {
		t.Fatalf("ReplaceDocumentUpload: %v", err)
	}
	if got.UploadID != updated.UploadID || got.FileName != "v2.txt" || got.FileHash != updated.FileHash ||
		got.ParseStatus != types.ParseStatusPending {
		t.Errorf("replaced Document = %+v, want the new upload, file metadata and pending status", got)
	}

	// The old upload ID is no longer current, so a second replacement of the
	// version the caller read finds no row.
	stale := updated
	stale.UploadID = uuid.New()
	if _, err := docs.ReplaceDocumentUpload(ctx, &stale, doc.UploadID); !errors.Is(err, ErrUploadChanged) {
		t.Errorf("ReplaceDocumentUpload with a stale previous upload = %v, want ErrUploadChanged", err)
	}
	if _, err := docs.ReplaceDocumentUpload(ctx, &stale, uuid.New()); !errors.Is(err, ErrUploadChanged) {
		t.Errorf("ReplaceDocumentUpload with an unknown previous upload = %v, want ErrUploadChanged", err)
	}

	if _, err := docs.DeleteDocument(ctx, doc.ID); err != nil {
		t.Fatalf("DeleteDocument: %v", err)
	}
	if _, err := docs.ReplaceDocumentUpload(ctx, &stale, doc.UploadID); !errors.Is(err, ErrDocumentNotFound) {
		t.Errorf("ReplaceDocumentUpload of a deleted Document = %v, want ErrDocumentNotFound", err)
	}
}

func TestLockDocumentReportsAMissingDocument(t *testing.T) {
	s, ids := seeded(t)
	ctx := context.Background()
	docs := NewDocumentRepository(s)
	doc := document(t, s, ids["alice"])
	if err := docs.LockDocument(ctx, doc.ID); err != nil {
		t.Errorf("LockDocument(%s) = %v, want nil", doc.ID, err)
	}
	if err := docs.LockDocument(ctx, uuid.New()); !errors.Is(err, ErrDocumentNotFound) {
		t.Errorf("LockDocument(unknown) = %v, want ErrDocumentNotFound", err)
	}
}

func TestGetAndLockDocumentUploadID(t *testing.T) {
	s, ids := seeded(t)
	ctx := context.Background()
	docs := NewDocumentRepository(s)
	doc := document(t, s, ids["alice"])

	got, err := docs.GetDocumentUploadID(ctx, doc.ID)
	if err != nil || got != doc.UploadID {
		t.Errorf("GetDocumentUploadID = %s, %v; want %s", got, err, doc.UploadID)
	}
	got, err = docs.LockDocumentUploadID(ctx, doc.ID)
	if err != nil || got != doc.UploadID {
		t.Errorf("LockDocumentUploadID = %s, %v; want %s", got, err, doc.UploadID)
	}
	if _, err := docs.GetDocumentUploadID(ctx, uuid.New()); !errors.Is(err, ErrDocumentNotFound) {
		t.Errorf("GetDocumentUploadID(unknown) = %v, want ErrDocumentNotFound", err)
	}
	if _, err := docs.LockDocumentUploadID(ctx, uuid.New()); !errors.Is(err, ErrDocumentNotFound) {
		t.Errorf("LockDocumentUploadID(unknown) = %v, want ErrDocumentNotFound", err)
	}
}

func TestReplaceAccessListReplacesEveryGrant(t *testing.T) {
	s, ids := seeded(t)
	ctx := context.Background()
	doc := documentGranted(t, s, ids["alice"], types.AccessGrants{
		PrincipalIDs: []uuid.UUID{ids["bob"]},
		GroupIDs:     []uuid.UUID{ids["legal"]},
	})
	docs := NewDocumentRepository(s)

	err := docs.ReplaceAccessList(ctx, doc.ID, types.AccessGrants{
		PrincipalIDs: []uuid.UUID{ids["alice"], ids["bob"], ids["bob"]},
		GroupIDs:     []uuid.UUID{ids["tax"]},
	})
	if err != nil {
		t.Fatalf("ReplaceAccessList: %v", err)
	}
	got, err := docs.GetAccessList(ctx, doc.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := &types.AccessList{Principals: []string{"alice", "bob"}, Groups: []string{"tax"}}
	if !slices.Equal(got.Principals, want.Principals) || !slices.Equal(got.Groups, want.Groups) {
		t.Errorf("access list = %+v, want %+v", got, want)
	}

	if err := docs.ReplaceAccessList(ctx, doc.ID, types.AccessGrants{}); err != nil {
		t.Fatalf("ReplaceAccessList(empty): %v", err)
	}
	if got, err = docs.GetAccessList(ctx, doc.ID); err != nil || len(got.Principals)+len(got.Groups) != 0 {
		t.Errorf("access list after an empty replacement = %+v, %v; want no grants", got, err)
	}
}

func TestDeleteDocumentRemovesItsChunksParentChunksAndAccessList(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.Migrated(t)
	s := db.NewStore(pool)
	owner, err := s.Querier(ctx).CreatePrincipal(ctx, sqlc.CreatePrincipalParams{Name: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	reader, err := s.Querier(ctx).CreatePrincipal(ctx, sqlc.CreatePrincipalParams{Name: "bob"})
	if err != nil {
		t.Fatal(err)
	}
	group, err := s.Querier(ctx).CreateGroup(ctx, "legal")
	if err != nil {
		t.Fatal(err)
	}
	doc := documentGranted(t, s, owner.ID, types.AccessGrants{
		PrincipalIDs: []uuid.UUID{reader.ID},
		GroupIDs:     []uuid.UUID{group.ID},
	})
	set := types.ChunkSet{
		Parents: []*types.ParentChunk{
			{Seq: 0, Content: "Điều 1. Phạm vi\nĐiều 2. Đối tượng", StartOffset: 0, EndOffset: 35},
		},
		Chunks: []*types.Chunk{
			{Seq: 0, Content: "Điều 1. Phạm vi", StartOffset: 0, EndOffset: 16},
			{Seq: 1, Content: "Điều 2. Đối tượng", StartOffset: 17, EndOffset: 35},
		},
		ParentOf: []int{0, 0},
	}
	if err := s.ExecTx(ctx, func(ctx context.Context) error {
		return NewChunkRepository(s).ReplaceChunks(ctx, doc.ID, set)
	}); err != nil {
		t.Fatalf("ReplaceChunks: %v", err)
	}

	docs := NewDocumentRepository(s)
	deletedUpload, err := docs.DeleteDocument(ctx, doc.ID)
	if err != nil {
		t.Fatalf("DeleteDocument: %v", err)
	}
	if deletedUpload != doc.UploadID {
		t.Errorf("DeleteDocument returned upload %s, want the row's %s", deletedUpload, doc.UploadID)
	}

	if _, err := docs.GetDocumentByID(ctx, doc.ID); !errors.Is(err, ErrDocumentNotFound) {
		t.Errorf("GetDocumentByID after delete = %v, want ErrDocumentNotFound", err)
	}
	for _, table := range []string{"chunks", "parent_chunks", "document_principals", "document_groups"} {
		var rows int
		if err := pool.QueryRow(ctx, "SELECT count(*) FROM "+table+" WHERE document_id = $1", doc.ID).Scan(&rows); err != nil {
			t.Fatalf("count %s: %v", table, err)
		}
		if rows != 0 {
			t.Errorf("%s holds %d rows for the deleted Document, want 0 by cascade", table, rows)
		}
	}
	if _, err := docs.DeleteDocument(ctx, uuid.New()); !errors.Is(err, ErrDocumentNotFound) {
		t.Errorf("DeleteDocument(unknown) = %v, want ErrDocumentNotFound", err)
	}
}

func TestSetParserRecordsTheParserAndAReplacementClearsIt(t *testing.T) {
	s, ids := seeded(t)
	ctx := context.Background()
	docs := NewDocumentRepository(s)
	doc := document(t, s, ids["alice"])

	stored, err := docs.GetDocumentByID(ctx, doc.ID)
	if err != nil {
		t.Fatalf("GetDocumentByID: %v", err)
	}
	if stored.Parser != nil {
		t.Errorf("a new Document's parser = %v, want nil", *stored.Parser)
	}

	if err := docs.SetParser(ctx, doc.ID, types.DocumentParserDocling); err != nil {
		t.Fatalf("SetParser: %v", err)
	}
	stored, err = docs.GetDocumentByID(ctx, doc.ID)
	if err != nil {
		t.Fatalf("GetDocumentByID after SetParser: %v", err)
	}
	if stored.Parser == nil || *stored.Parser != types.DocumentParserDocling {
		t.Errorf("parser = %v, want %q", stored.Parser, types.DocumentParserDocling)
	}

	if err := docs.SetParser(ctx, uuid.New(), types.DocumentParserAnydoc); !errors.Is(err, ErrDocumentNotFound) {
		t.Errorf("SetParser(missing Document) = %v, want ErrDocumentNotFound", err)
	}

	updated := *doc
	updated.UploadID = uuid.New()
	updated.FileName = "v2.txt"
	updated.FileType = "txt"
	updated.FileSize = 2
	updated.FileHash = uuid.NewString()
	updated.ObjectKey = "documents/" + doc.ID.String() + "/" + updated.UploadID.String() + "/source"
	replaced, err := docs.ReplaceDocumentUpload(ctx, &updated, doc.UploadID)
	if err != nil {
		t.Fatalf("ReplaceDocumentUpload: %v", err)
	}
	if replaced.Parser != nil {
		t.Errorf("replaced Document's parser = %v, want nil cleared with the other per-upload fields", *replaced.Parser)
	}
	stored, err = docs.GetDocumentByID(ctx, doc.ID)
	if err != nil {
		t.Fatalf("GetDocumentByID after replacement: %v", err)
	}
	if stored.Parser != nil {
		t.Errorf("stored parser after replacement = %v, want nil", *stored.Parser)
	}
}
