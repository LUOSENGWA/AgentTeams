package taskforge

import "testing"

func TestULID(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 100; i++ {
		id, err := newULID()
		if err != nil {
			t.Fatalf("newULID: %v", err)
		}
		if len(id) != 26 || !validULID(id) {
			t.Fatalf("invalid ULID %q", id)
		}
		if seen[id] {
			t.Fatalf("duplicate ULID %q", id)
		}
		seen[id] = true
	}
	if validULID("not-a-ulid") || validULID("01ARZ3NDEKTSV4RRFFQ69G5FA") {
		t.Fatal("invalid ULIDs accepted")
	}
}
