package aussiedb

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestDBOpenClose(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "aussiedb-test-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)

	dbPath := filepath.Join(tmpDir, "test")

	// Open (creates new)
	db, err := Open(dbPath)
	if err != nil {
		t.Fatalf("failed to open: %v", err)
	}

	// Verify files were created
	if _, err := os.Stat(dbPath + ".db"); os.IsNotExist(err) {
		t.Error("expected .db file to exist")
	}
	if _, err := os.Stat(dbPath + ".wal"); os.IsNotExist(err) {
		t.Error("expected .wal file to exist")
	}

	// Close
	if err := db.Close(); err != nil {
		t.Fatalf("failed to close: %v", err)
	}

	// Reopen
	db2, err := Open(dbPath)
	if err != nil {
		t.Fatalf("failed to reopen: %v", err)
	}
	defer db2.Close()
}

func TestDBSimpleOperations(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "aussiedb-test-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)

	db, err := Open(filepath.Join(tmpDir, "test"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// Put
	if err := db.Put([]byte("hello"), []byte("world")); err != nil {
		t.Fatalf("failed to put: %v", err)
	}

	// Get
	val, found, err := db.Get([]byte("hello"))
	if err != nil {
		t.Fatal(err)
	}
	if !found {
		t.Error("expected to find key")
	}
	if string(val) != "world" {
		t.Errorf("expected 'world', got '%s'", val)
	}

	// Get non-existent
	_, found, err = db.Get([]byte("nonexistent"))
	if err != nil {
		t.Fatal(err)
	}
	if found {
		t.Error("should not find nonexistent key")
	}

	// Delete
	deleted, err := db.Delete([]byte("hello"))
	if err != nil {
		t.Fatal(err)
	}
	if !deleted {
		t.Error("expected delete to succeed")
	}

	// Verify deleted
	_, found, _ = db.Get([]byte("hello"))
	if found {
		t.Error("key should be deleted")
	}
}

func TestDBPersistence(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "aussiedb-test-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)

	dbPath := filepath.Join(tmpDir, "test")

	// Open and write data
	db, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}

	db.Put([]byte("persistent"), []byte("data"))
	db.Put([]byte("another"), []byte("value"))

	db.Close()

	// Reopen and verify data survived
	db2, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()

	val, found, _ := db2.Get([]byte("persistent"))
	if !found || string(val) != "data" {
		t.Errorf("expected 'data', got '%s', found=%v", val, found)
	}

	val, found, _ = db2.Get([]byte("another"))
	if !found || string(val) != "value" {
		t.Errorf("expected 'value', got '%s', found=%v", val, found)
	}
}

func TestDBExplicitTransaction(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "aussiedb-test-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)

	db, err := Open(filepath.Join(tmpDir, "test"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// Transaction with multiple operations
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}

	tx.Put([]byte("a"), []byte("1"))
	tx.Put([]byte("b"), []byte("2"))
	tx.Put([]byte("c"), []byte("3"))

	// Read within transaction (should see uncommitted data)
	val, found, _ := tx.Get([]byte("b"))
	if !found || string(val) != "2" {
		t.Error("should see uncommitted data within transaction")
	}

	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	// Verify all committed
	val, found, _ = db.Get([]byte("a"))
	if !found || string(val) != "1" {
		t.Error("a should be committed")
	}
	val, found, _ = db.Get([]byte("c"))
	if !found || string(val) != "3" {
		t.Error("c should be committed")
	}
}

func TestDBTransactionRollback(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "aussiedb-test-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)

	db, err := Open(filepath.Join(tmpDir, "test"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// Commit some data first
	db.Put([]byte("committed"), []byte("yes"))

	// Start transaction and rollback
	tx, _ := db.Begin()
	tx.Put([]byte("rolledback"), []byte("no"))
	tx.Rollback()

	// Committed data should exist
	_, found, _ := db.Get([]byte("committed"))
	if !found {
		t.Error("committed data should exist")
	}

	// Rolled back data should not exist
	_, found, _ = db.Get([]byte("rolledback"))
	if found {
		t.Error("rolled back data should not exist")
	}
}

func TestDBManyKeys(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "aussiedb-test-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)

	db, err := Open(filepath.Join(tmpDir, "test"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// Insert many keys
	n := 500
	for i := 0; i < n; i++ {
		key := fmt.Sprintf("key%05d", i)
		value := fmt.Sprintf("value%05d", i)
		if err := db.Put([]byte(key), []byte(value)); err != nil {
			t.Fatalf("failed to put %s: %v", key, err)
		}
	}

	// Verify all keys
	for i := 0; i < n; i++ {
		key := fmt.Sprintf("key%05d", i)
		expectedValue := fmt.Sprintf("value%05d", i)
		val, found, err := db.Get([]byte(key))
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

func TestDBManyKeysWithReopen(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "aussiedb-test-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)

	dbPath := filepath.Join(tmpDir, "test")

	// Write many keys
	db, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}

	n := 200
	for i := 0; i < n; i++ {
		key := fmt.Sprintf("key%05d", i)
		value := fmt.Sprintf("value%05d", i)
		db.Put([]byte(key), []byte(value))
	}
	db.Close()

	// Reopen and verify
	db2, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()

	for i := 0; i < n; i++ {
		key := fmt.Sprintf("key%05d", i)
		expectedValue := fmt.Sprintf("value%05d", i)
		val, found, _ := db2.Get([]byte(key))
		if !found || string(val) != expectedValue {
			t.Errorf("key %s: expected %s, got %s, found=%v", key, expectedValue, val, found)
		}
	}
}