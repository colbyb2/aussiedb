package aussiedb

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWALBasicOperations(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "aussiedb-wal-test-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)

	walPath := filepath.Join(tmpDir, "test.wal")

	// Create WAL
	wal, err := OpenWAL(walPath)
	if err != nil {
		t.Fatalf("failed to create WAL: %v", err)
	}

	// Begin a transaction
	txnID, err := wal.Begin()
	if err != nil {
		t.Fatalf("failed to begin transaction: %v", err)
	}
	if txnID != 1 {
		t.Errorf("expected txnID 1, got %d", txnID)
	}

	// Log some page writes
	pageData1 := make([]byte, PageSize)
	copy(pageData1, []byte("page 1 data"))
	if err := wal.LogPage(1, pageData1); err != nil {
		t.Fatalf("failed to log page 1: %v", err)
	}

	pageData2 := make([]byte, PageSize)
	copy(pageData2, []byte("page 2 data"))
	if err := wal.LogPage(2, pageData2); err != nil {
		t.Fatalf("failed to log page 2: %v", err)
	}

	// Commit
	if err := wal.Commit(); err != nil {
		t.Fatalf("failed to commit: %v", err)
	}

	// Close and reopen
	if err := wal.Close(); err != nil {
		t.Fatal(err)
	}

	wal2, err := OpenWAL(walPath)
	if err != nil {
		t.Fatalf("failed to reopen WAL: %v", err)
	}
	defer wal2.Close()

	// Recover should return the two page writes
	actions, err := wal2.Recover()
	if err != nil {
		t.Fatalf("failed to recover: %v", err)
	}

	if len(actions) != 2 {
		t.Errorf("expected 2 recovery actions, got %d", len(actions))
	}

	// Verify the data
	foundPage1, foundPage2 := false, false
	for _, action := range actions {
		if action.PageID == 1 {
			foundPage1 = true
			if string(action.Data[:11]) != "page 1 data" {
				t.Errorf("page 1 data mismatch")
			}
		}
		if action.PageID == 2 {
			foundPage2 = true
			if string(action.Data[:11]) != "page 2 data" {
				t.Errorf("page 2 data mismatch")
			}
		}
	}
	if !foundPage1 || !foundPage2 {
		t.Error("missing expected pages in recovery")
	}
}

func TestWALUncommittedTransaction(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "aussiedb-wal-test-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)

	walPath := filepath.Join(tmpDir, "test.wal")

	// Create WAL and write an uncommitted transaction
	wal, err := OpenWAL(walPath)
	if err != nil {
		t.Fatal(err)
	}

	_, err = wal.Begin()
	if err != nil {
		t.Fatal(err)
	}

	pageData := make([]byte, PageSize)
	copy(pageData, []byte("uncommitted data"))
	wal.LogPage(1, pageData)

	// Close WITHOUT committing (simulates crash)
	wal.Close()

	// Reopen and recover
	wal2, err := OpenWAL(walPath)
	if err != nil {
		t.Fatal(err)
	}
	defer wal2.Close()

	actions, err := wal2.Recover()
	if err != nil {
		t.Fatal(err)
	}

	// Should have NO recovery actions - transaction wasn't committed
	if len(actions) != 0 {
		t.Errorf("expected 0 recovery actions for uncommitted txn, got %d", len(actions))
	}
}

func TestWALRollback(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "aussiedb-wal-test-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)

	walPath := filepath.Join(tmpDir, "test.wal")

	wal, err := OpenWAL(walPath)
	if err != nil {
		t.Fatal(err)
	}

	// Transaction 1: committed
	wal.Begin()
	pageData1 := make([]byte, PageSize)
	copy(pageData1, []byte("committed"))
	wal.LogPage(1, pageData1)
	wal.Commit()

	// Transaction 2: rolled back
	wal.Begin()
	pageData2 := make([]byte, PageSize)
	copy(pageData2, []byte("rolled back"))
	wal.LogPage(2, pageData2)
	wal.Rollback()

	wal.Close()

	// Recover
	wal2, err := OpenWAL(walPath)
	if err != nil {
		t.Fatal(err)
	}
	defer wal2.Close()

	actions, err := wal2.Recover()
	if err != nil {
		t.Fatal(err)
	}

	// Should only have page 1 (from committed transaction)
	if len(actions) != 1 {
		t.Errorf("expected 1 recovery action, got %d", len(actions))
	}
	if len(actions) > 0 && actions[0].PageID != 1 {
		t.Errorf("expected page 1, got page %d", actions[0].PageID)
	}
}

func TestWALTruncate(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "aussiedb-wal-test-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)

	walPath := filepath.Join(tmpDir, "test.wal")

	wal, err := OpenWAL(walPath)
	if err != nil {
		t.Fatal(err)
	}

	// Write some data
	wal.Begin()
	pageData := make([]byte, PageSize)
	wal.LogPage(1, pageData)
	wal.Commit()

	// Truncate
	if err := wal.Truncate(); err != nil {
		t.Fatalf("failed to truncate: %v", err)
	}

	// Recover should return nothing
	actions, err := wal.Recover()
	if err != nil {
		t.Fatal(err)
	}
	if len(actions) != 0 {
		t.Errorf("expected 0 actions after truncate, got %d", len(actions))
	}

	wal.Close()
}