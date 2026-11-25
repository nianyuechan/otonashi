package logier

import "testing"

func TestLRUIndexOrderAndRemoval(t *testing.T) {
	index := newLRUIndex(3)
	index.add("a")
	index.add("b")
	index.add("c")
	if keys := index.keys(); len(keys) != 3 || keys[0] != "a" || keys[2] != "c" {
		t.Fatalf("keys = %v", keys)
	}
	if !index.touch("a") {
		t.Fatal("touch of a present key failed")
	}
	if keys := index.keys(); keys[2] != "a" || keys[0] != "b" {
		t.Fatalf("touch did not move the key to the back: %v", keys)
	}
	if front, ok := index.front(); !ok || front != "b" {
		t.Fatalf("front = %q ok=%v, want b", front, ok)
	}
	if !index.remove("b") {
		t.Fatal("remove of a present key failed")
	}
	if index.contains("b") {
		t.Fatal("removed key still present")
	}
	if keys := index.keys(); keys[0] != "c" || keys[1] != "a" {
		t.Fatalf("keys after removal = %v", keys)
	}
	if index.remove("missing") {
		t.Fatal("remove of an unknown key reported success")
	}
	if index.len() != 2 {
		t.Fatalf("len = %d, want 2", index.len())
	}
}

func TestLRUIndexAddIsIdempotent(t *testing.T) {
	index := newLRUIndex(2)
	index.add("a")
	index.add("b")
	index.add("a")
	if index.len() != 2 {
		t.Fatalf("duplicate add grew the index to %d", index.len())
	}
	if keys := index.keys(); keys[0] != "b" || keys[1] != "a" {
		t.Fatalf("keys = %v, want refreshed order [b a]", keys)
	}
}

func TestLRUIndexStaysEmptyAfterRemovals(t *testing.T) {
	index := newLRUIndex(0)
	if _, ok := index.front(); ok {
		t.Fatal("empty index returned a victim")
	}
	if index.len() != 0 {
		t.Fatalf("len = %d, want 0", index.len())
	}
	index.add("one")
	index.remove("one")
	if index.len() != 0 || index.contains("one") {
		t.Fatalf("index not clean after removal: len=%d", index.len())
	}
	if _, ok := index.front(); ok {
		t.Fatal("index returned a victim after its only key was removed")
	}
}
