package service

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/phongnd2802/trelis/internal/application/service/file/filetest"
	"github.com/phongnd2802/trelis/internal/tracing/spantest"
	"github.com/phongnd2802/trelis/internal/types"
)

func TestAReconcilerStartIsItsOwnRootSpan(t *testing.T) {
	recorder := spantest.Capture(t)
	document := types.PendingDocument{DocumentID: uuid.New(), UploadID: uuid.New()}
	documents := &fakeReconcileDocuments{
		pending: []types.PendingDocument{document},
		uploads: map[uuid.UUID]types.DocumentUpload{},
	}
	svc := testReconciler(documents, filetest.NewMemory(), &fakeReconcileStarter{})

	if err := svc.restartPending(context.Background()); err != nil {
		t.Fatalf("restartPending: %v", err)
	}

	spans := recorder.Ended()
	if len(spans) != 1 {
		t.Fatalf("recorded %d spans, want 1", len(spans))
	}
	ended := spans[0]
	if ended.Name() != "reconcile" {
		t.Errorf("span name = %q, want reconcile", ended.Name())
	}
	if ended.Parent().IsValid() {
		t.Error("a reconciler start has a parent, want its own trace root")
	}
	for key, want := range map[string]string{
		"trelis.document.id": document.DocumentID.String(),
		"trelis.upload.id":   document.UploadID.String(),
	} {
		value, ok := spantest.Attribute(ended, key)
		if !ok || value.AsString() != want {
			t.Errorf("%s = %q (present %v), want %q", key, value.AsString(), ok, want)
		}
	}
}
