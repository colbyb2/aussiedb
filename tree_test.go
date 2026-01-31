package aussiedb

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func setupTestTree(t *testing.T) (*BTree, string, func()) {
	tmpDir, err := os.MkdirTemp("", "aussiedb-tree-test-*")
	if err != nil {
		t.Fatal(err)
	}

	dbPath := filepath.Join(tmpDir, "test.db")
	walPath := filepath.Join(tmpDir, "test.wal")

	pager, err := OpenPager(dbPath)
	if err != nil {
		os.RemoveAll(tmpDir)
		t.Fatal(err)
	}

	wal, err := OpenWAL(walPath)
	if err != nil {
		pager.Close()
		os.RemoveAll(tmpDir)
		t.Fatal(err)
	}

	tree := NewBTree(pager, wal)

	cleanup := func() {
		wal.Close()
		pager.Close()
		os.RemoveAll(tmpDir)
	}

	return tree, tmpDir, cleanup
}

func TestBTreeBasicOperations(t *testing.T) {
	tree, _, cleanup := setupTestTree(t)
	defer cleanup()

	// Start a transaction
	if err := tree.Begin(); err != nil {
		t.Fatal(err)
	}

	// Insert some data
	if err := tree.Put([]byte("apple"), []byte("red")); err != nil {
		t.Fatalf("failed to put apple: %v", err)
	}
	if err := tree.Put([]byte("banana"), []byte("yellow")); err != nil {
		t.Fatalf("failed to put banana: %v", err)
	}
	if err := tree.Put([]byte("cherry"), []byte("red")); err != nil {
		t.Fatalf("failed to put cherry: %v", err)
	}

	// Commit
	if err := tree.Commit(); err != nil {
		t.Fatalf("failed to commit: %v", err)
	}

	// Read back the data
	val, found, err := tree.Get([]byte("banana"))
	if err != nil {
		t.Fatal(err)
	}
	if !found {
		t.Error("expected to find banana")
	}
	if string(val) != "yellow" {
		t.Errorf("expected yellow, got %s", val)
	}

	// Test not found
	_, found, err = tree.Get([]byte("dragonfruit"))
	if err != nil {
		t.Fatal(err)
	}
	if found {
		t.Error("should not find dragonfruit")
	}
}

func TestBTreeUpdate(t *testing.T) {
	tree, _, cleanup := setupTestTree(t)
	defer cleanup()

	// Insert
	tree.Begin()
	tree.Put([]byte("key"), []byte("value1"))
	tree.Commit()

	// Update
	tree.Begin()
	tree.Put([]byte("key"), []byte("value2"))
	tree.Commit()

	// Verify update
	val, found, _ := tree.Get([]byte("key"))
	if !found || string(val) != "value2" {
		t.Errorf("expected value2, got %s", val)
	}
}

func TestBTreeDelete(t *testing.T) {
	tree, _, cleanup := setupTestTree(t)
	defer cleanup()

	// Insert
	tree.Begin()
	tree.Put([]byte("a"), []byte("1"))
	tree.Put([]byte("b"), []byte("2"))
	tree.Put([]byte("c"), []byte("3"))
	tree.Commit()

	// Delete
	tree.Begin()
	deleted, err := tree.Delete([]byte("b"))
	if err != nil {
		t.Fatal(err)
	}
	if !deleted {
		t.Error("expected delete to succeed")
	}
	tree.Commit()

	// Verify deletion
	_, found, _ := tree.Get([]byte("b"))
	if found {
		t.Error("b should be deleted")
	}

	// Other keys should still exist
	_, found, _ = tree.Get([]byte("a"))
	if !found {
		t.Error("a should still exist")
	}
	_, found, _ = tree.Get([]byte("c"))
	if !found {
		t.Error("c should still exist")
	}
}

func TestBTreeRollback(t *testing.T) {
	tree, _, cleanup := setupTestTree(t)
	defer cleanup()

	// Insert and commit
	tree.Begin()
	tree.Put([]byte("committed"), []byte("yes"))
	tree.Commit()

	// Insert and rollback
	tree.Begin()
	tree.Put([]byte("rolledback"), []byte("no"))
	tree.Rollback()

	// Committed data should exist
	_, found, _ := tree.Get([]byte("committed"))
	if !found {
		t.Error("committed data should exist")
	}

	// Rolled back data should NOT exist
	_, found, _ = tree.Get([]byte("rolledback"))
	if found {
		t.Error("rolled back data should not exist")
	}
}

func TestBTreeManyInserts(t *testing.T) {
	tree, _, cleanup := setupTestTree(t)
	defer cleanup()

	// Insert many keys to trigger splits
	tree.Begin()
	for i := 0; i < 100; i++ {
		key := fmt.Sprintf("key%03d", i)
		value := fmt.Sprintf("value%03d", i)
		if err := tree.Put([]byte(key), []byte(value)); err != nil {
			t.Fatalf("failed to put %s: %v", key, err)
		}
	}
	tree.Commit()

	// Verify all keys are readable
	for i := 0; i < 100; i++ {
		key := fmt.Sprintf("key%03d", i)
		expectedValue := fmt.Sprintf("value%03d", i)
		val, found, err := tree.Get([]byte(key))
		if err != nil {
			t.Fatal(err)
		}
		if !found {
			t.Errorf("key %s not found", key)
			continue
		}
		if string(val) != expectedValue {
			t.Errorf("key %s: expected %s, got %s", key, expectedValue, val)
		}
	}
}