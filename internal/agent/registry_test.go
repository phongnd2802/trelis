package agent

import "testing"

func TestNewRegistryPanicsOnANilTool(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("NewRegistry(nil) = nil panic, want a startup programming error")
		}
	}()
	NewRegistry(nil)
}

func TestNewRegistryPanicsOnADuplicateName(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("NewRegistry with a duplicate name = nil panic, want a startup programming error")
		}
	}()
	NewRegistry(&fakeTool{name: "chunk_search"}, &fakeTool{name: "chunk_search"})
}
