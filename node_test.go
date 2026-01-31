package aussiedb

import (
	"bytes"
	"testing"
)

func TestLeafNodeBasicOperations(t *testing.T) {
	leaf := NewLeafNode(1)

	// Test put (insert)
	wasUpdate := leaf.put([]byte("banana"), []byte("yellow"))
	if wasUpdate {
		t.Error("expected insert, got update")
	}

	leaf.put([]byte("apple"), []byte("red"))
	leaf.put([]byte("cherry"), []byte("red"))

	// Keys should be sorted: apple, banana, cherry
	if leaf.numKeys() != 3 {
		t.Errorf("expected 3 keys, got %d", leaf.numKeys())
	}

	// Test get
	val, found := leaf.get([]byte("banana"))
	if !found {
		t.Error("expected to find banana")
	}
	if string(val) != "yellow" {
		t.Errorf("expected yellow, got %s", val)
	}

	// Test get non-existent
	_, found = leaf.get([]byte("dragonfruit"))
	if found {
		t.Error("should not find dragonfruit")
	}

	// Test update
	wasUpdate = leaf.put([]byte("banana"), []byte("ripe"))
	if !wasUpdate {
		t.Error("expected update, got insert")
	}
	val, _ = leaf.get([]byte("banana"))
	if string(val) != "ripe" {
		t.Errorf("expected ripe, got %s", val)
	}

	// Test delete
	deleted := leaf.delete([]byte("banana"))
	if !deleted {
		t.Error("expected delete to succeed")
	}
	if leaf.numKeys() != 2 {
		t.Errorf("expected 2 keys after delete, got %d", leaf.numKeys())
	}
	_, found = leaf.get([]byte("banana"))
	if found {
		t.Error("banana should be gone")
	}
}

func TestLeafNodeSplit(t *testing.T) {
	leaf := NewLeafNode(1)

	// Insert enough keys to make splitting meaningful
	keys := []string{"a", "b", "c", "d", "e", "f"}
	for _, k := range keys {
		leaf.put([]byte(k), []byte(k+"-value"))
	}

	// Split the leaf
	right, separator := leaf.splitLeaf(2)

	// Check separator (should be first key of right node)
	if string(separator) != "d" {
		t.Errorf("expected separator 'd', got '%s'", separator)
	}

	// Left should have [a, b, c]
	if leaf.numKeys() != 3 {
		t.Errorf("left should have 3 keys, got %d", leaf.numKeys())
	}

	// Right should have [d, e, f]
	if right.numKeys() != 3 {
		t.Errorf("right should have 3 keys, got %d", right.numKeys())
	}

	// Verify all data is still accessible
	val, found := leaf.get([]byte("a"))
	if !found || string(val) != "a-value" {
		t.Error("left node should contain 'a'")
	}

	val, found = right.get([]byte("f"))
	if !found || string(val) != "f-value" {
		t.Error("right node should contain 'f'")
	}

	// Check leaf chain pointers
	if leaf.next != 2 {
		t.Errorf("left.next should point to right node (2), got %d", leaf.next)
	}
	if right.prev != 1 {
		t.Errorf("right.prev should point to left node (1), got %d", right.prev)
	}
}

func TestInternalNodeOperations(t *testing.T) {
	internal := NewInternalNode(1)

	// Start with one child (before any keys)
	internal.children = append(internal.children, 10) // Page 10

	// Insert first separator and child
	internal.insertChild(0, []byte("m"), 20) // Page 20 for keys >= "m"

	// Now we have: children=[10, 20], keys=["m"]
	// Meaning: page 10 has keys < "m", page 20 has keys >= "m"

	if internal.numKeys() != 1 {
		t.Errorf("expected 1 key, got %d", internal.numKeys())
	}

	// Test findChild
	child := internal.findChild([]byte("apple")) // < "m", should go to page 10
	if child != 10 {
		t.Errorf("expected child 10 for 'apple', got %d", child)
	}

	child = internal.findChild([]byte("zebra")) // >= "m", should go to page 20
	if child != 20 {
		t.Errorf("expected child 20 for 'zebra', got %d", child)
	}

	child = internal.findChild([]byte("m")) // exactly "m", should go to page 20 (>= separator)
	if child != 20 {
		t.Errorf("expected child 20 for 'm', got %d", child)
	}
}

func TestInternalNodeSplit(t *testing.T) {
	internal := NewInternalNode(1)

	// Build an internal node with 5 keys and 6 children
	internal.keys = [][]byte{[]byte("b"), []byte("d"), []byte("f"), []byte("h"), []byte("j")}
	internal.children = []PageID{10, 20, 30, 40, 50, 60}

	// Split it
	right, separator := internal.splitInternal(2)

	// Separator should be "f" (the middle key, moved up)
	if string(separator) != "f" {
		t.Errorf("expected separator 'f', got '%s'", separator)
	}

	// Left should have keys [b, d] and children [10, 20, 30]
	if internal.numKeys() != 2 {
		t.Errorf("left should have 2 keys, got %d", internal.numKeys())
	}
	if len(internal.children) != 3 {
		t.Errorf("left should have 3 children, got %d", len(internal.children))
	}

	// Right should have keys [h, j] and children [40, 50, 60]
	if right.numKeys() != 2 {
		t.Errorf("right should have 2 keys, got %d", right.numKeys())
	}
	if len(right.children) != 3 {
		t.Errorf("right should have 3 children, got %d", len(right.children))
	}

	// Verify the separator key is NOT in either node
	for _, k := range internal.keys {
		if bytes.Equal(k, []byte("f")) {
			t.Error("separator 'f' should not be in left node")
		}
	}
	for _, k := range right.keys {
		if bytes.Equal(k, []byte("f")) {
			t.Error("separator 'f' should not be in right node")
		}
	}
}