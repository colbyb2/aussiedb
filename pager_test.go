package aussiedb

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPagerCreateAndReopen(t *testing.T) {
	// Create a temp directory for our test database
	tmpDir, err := os.MkdirTemp("", "aussiedb-test-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)

	dbPath := filepath.Join(tmpDir, "test.db")

	// Create a new database
	pager, err := OpenPager(dbPath)
	if err != nil {
		t.Fatalf("failed to create database: %v", err)
	}

	// Verify initial state
	if pager.RootPageID() != 1 {
		t.Errorf("expected root page ID 1, got %d", pager.RootPageID())
	}

	// Read the root node (should be an empty leaf)
	root, err := pager.ReadNode(pager.RootPageID())
	if err != nil {
		t.Fatalf("failed to read root: %v", err)
	}
	if !root.isLeaf {
		t.Error("root should be a leaf")
	}
	if root.numKeys() != 0 {
		t.Errorf("root should be empty, has %d keys", root.numKeys())
	}

	// Add some data to the root
	root.put([]byte("hello"), []byte("world"))
	root.put([]byte("foo"), []byte("bar"))
	root.put([]byte("aussie"), []byte("dog"))

	// Write it back
	if err := pager.WriteNode(root); err != nil {
		t.Fatalf("failed to write root: %v", err)
	}

	// Close the database
	if err := pager.Close(); err != nil {
		t.Fatalf("failed to close: %v", err)
	}

	// Reopen the database
	pager2, err := OpenPager(dbPath)
	if err != nil {
		t.Fatalf("failed to reopen database: %v", err)
	}
	defer pager2.Close()

	// Read the root again
	root2, err := pager2.ReadNode(pager2.RootPageID())
	if err != nil {
		t.Fatalf("failed to read root after reopen: %v", err)
	}

	// Verify the data survived
	if root2.numKeys() != 3 {
		t.Errorf("expected 3 keys, got %d", root2.numKeys())
	}

	val, found := root2.get([]byte("hello"))
	if !found || string(val) != "world" {
		t.Errorf("expected hello=world, got %s, found=%v", val, found)
	}

	val, found = root2.get([]byte("aussie"))
	if !found || string(val) != "dog" {
		t.Errorf("expected aussie=dog, got %s, found=%v", val, found)
	}
}

func TestPagerInvalidFile(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "aussiedb-test-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)

	// Create a file with garbage content
	garbagePath := filepath.Join(tmpDir, "garbage.db")
	if err := os.WriteFile(garbagePath, []byte("this is not a database"), 0644); err != nil {
		t.Fatal(err)
	}

	// Try to open it - should fail
	_, err = OpenPager(garbagePath)
	if err == nil {
		t.Error("expected error opening garbage file")
	}
}

func TestPagerNodeRoundTrip(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "aussiedb-test-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)

	dbPath := filepath.Join(tmpDir, "test.db")
	pager, err := OpenPager(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer pager.Close()

	// Create and write an internal node
	internal := pager.AllocateNode(false)
	internal.keys = [][]byte{[]byte("m"), []byte("z")}
	internal.children = []PageID{10, 20, 30}

	if err := pager.WriteNode(internal); err != nil {
		t.Fatalf("failed to write internal node: %v", err)
	}

	// Read it back
	readBack, err := pager.ReadNode(internal.pageID)
	if err != nil {
		t.Fatalf("failed to read internal node: %v", err)
	}

	// Verify
	if readBack.isLeaf {
		t.Error("should be internal node")
	}
	if readBack.numKeys() != 2 {
		t.Errorf("expected 2 keys, got %d", readBack.numKeys())
	}
	if string(readBack.keys[0]) != "m" || string(readBack.keys[1]) != "z" {
		t.Errorf("keys don't match: %v", readBack.keys)
	}
	if len(readBack.children) != 3 {
		t.Errorf("expected 3 children, got %d", len(readBack.children))
	}
	if readBack.children[0] != 10 || readBack.children[1] != 20 || readBack.children[2] != 30 {
		t.Errorf("children don't match: %v", readBack.children)
	}
}