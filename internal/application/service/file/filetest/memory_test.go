package filetest

import (
	"context"
	"io"
	"testing"
)

func TestPutObjectStoresAndOverwrites(t *testing.T) {
	ctx := context.Background()
	files := NewMemory()

	if err := files.PutObject(ctx, "documents/a/1/figures/1.png", []byte("first"), "image/png"); err != nil {
		t.Fatalf("PutObject: %v", err)
	}
	if err := files.PutObject(ctx, "documents/a/1/figures/1.png", []byte("second"), "image/png"); err != nil {
		t.Fatalf("second PutObject: %v", err)
	}

	body, err := files.GetFile(ctx, "documents/a/1/figures/1.png")
	if err != nil {
		t.Fatalf("GetFile: %v", err)
	}
	data, err := io.ReadAll(body)
	if err != nil {
		t.Fatalf("read the stored object: %v", err)
	}
	if err := body.Close(); err != nil {
		t.Fatalf("close the stored object: %v", err)
	}
	if got := string(data); got != "second" {
		t.Errorf("stored object = %q, want the bytes of the second PutObject", got)
	}
}
