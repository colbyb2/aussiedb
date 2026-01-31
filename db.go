package aussiedb

import (
	"fmt"
	"os"
	"path/filepath"
)

// DB is the main database handle.
// All interactions with AussieDB go through this struct.
type DB struct {
	path  string // Path to the .db file (without extension)
	pager *Pager
	wal   *WAL
	tree  *BTree
}

// Open opens an existing database or creates a new one.
//
// The path should be without extension. Two files will be created:
//   - path.db  (main database file)
//   - path.wal (write-ahead log)
//
// Example:
//
//	db, err := aussiedb.Open("/data/myapp")
//	// Creates /data/myapp.db and /data/myapp.wal
func Open(path string) (*DB, error) {
	dbPath := path + ".db"
	walPath := path + ".wal"

	// Ensure the directory exists
	dir := filepath.Dir(path)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return nil, fmt.Errorf("failed to create directory: %w", err)
		}
	}

	// Open or create the WAL first
	wal, err := OpenWAL(walPath)
	if err != nil {
		return nil, fmt.Errorf("failed to open WAL: %w", err)
	}

	// Open or create the pager
	pager, err := OpenPager(dbPath)
	if err != nil {
		wal.Close()
		return nil, fmt.Errorf("failed to open database: %w", err)
	}

	// Run recovery - replay any committed transactions from WAL
	if err := runRecovery(pager, wal); err != nil {
		pager.Close()
		wal.Close()
		return nil, fmt.Errorf("recovery failed: %w", err)
	}

	// Create the B+ tree
	tree := NewBTree(pager, wal)

	return &DB{
		path:  path,
		pager: pager,
		wal:   wal,
		tree:  tree,
	}, nil
}

// runRecovery replays committed transactions from the WAL to the main database.
func runRecovery(pager *Pager, wal *WAL) error {
	actions, err := wal.Recover()
	if err != nil {
		return fmt.Errorf("failed to read WAL: %w", err)
	}

	if len(actions) == 0 {
		return nil // Nothing to recover
	}

	// Apply each page write to the main database
	for _, action := range actions {
		if err := pager.writePage(action.PageID, action.Data); err != nil {
			return fmt.Errorf("failed to apply page %d: %w", action.PageID, err)
		}
	}

	// Sync to ensure all recovered data is on disk
	if err := pager.file.Sync(); err != nil {
		return fmt.Errorf("failed to sync after recovery: %w", err)
	}

	// Truncate the WAL - all recovered data is now safely in main file
	if err := wal.Truncate(); err != nil {
		return fmt.Errorf("failed to truncate WAL after recovery: %w", err)
	}

	return nil
}

// Close closes the database.
// Always call this when done to ensure data is flushed and files are closed.
func (db *DB) Close() error {
	var errs []error

	if db.wal != nil {
		if err := db.wal.Close(); err != nil {
			errs = append(errs, fmt.Errorf("failed to close WAL: %w", err))
		}
	}

	if db.pager != nil {
		if err := db.pager.Close(); err != nil {
			errs = append(errs, fmt.Errorf("failed to close pager: %w", err))
		}
	}

	if len(errs) > 0 {
		return errs[0] // Return first error
	}
	return nil
}

// Get retrieves a value by key.
// Returns the value and true if found, nil and false if not found.
func (db *DB) Get(key []byte) ([]byte, bool, error) {
	return db.tree.Get(key)
}

// Put inserts or updates a key-value pair.
// This is an auto-committing operation - each Put is its own transaction.
// For multiple operations in one transaction, use Begin().
func (db *DB) Put(key, value []byte) error {
	if err := db.tree.Begin(); err != nil {
		return err
	}

	if err := db.tree.Put(key, value); err != nil {
		db.tree.Rollback()
		return err
	}

	return db.tree.Commit()
}

// Delete removes a key from the database.
// Returns true if the key was found and deleted, false if not found.
// This is an auto-committing operation.
func (db *DB) Delete(key []byte) (bool, error) {
	if err := db.tree.Begin(); err != nil {
		return false, err
	}

	deleted, err := db.tree.Delete(key)
	if err != nil {
		db.tree.Rollback()
		return false, err
	}

	if err := db.tree.Commit(); err != nil {
		return false, err
	}

	return deleted, nil
}

// Tx represents an explicit transaction.
// Use db.Begin() to create one.
type Tx struct {
	db       *DB
	active   bool
}

// Begin starts a new transaction.
// You must call either Commit() or Rollback() when done.
//
// Example:
//
//	tx, err := db.Begin()
//	if err != nil {
//	    return err
//	}
//	defer tx.Rollback() // No-op if already committed
//
//	tx.Put([]byte("a"), []byte("1"))
//	tx.Put([]byte("b"), []byte("2"))
//	return tx.Commit()
func (db *DB) Begin() (*Tx, error) {
	if err := db.tree.Begin(); err != nil {
		return nil, err
	}

	return &Tx{
		db:     db,
		active: true,
	}, nil
}

// Get retrieves a value within the transaction.
// This sees uncommitted changes from the current transaction.
func (tx *Tx) Get(key []byte) ([]byte, bool, error) {
	if !tx.active {
		return nil, false, fmt.Errorf("transaction is not active")
	}
	return tx.db.tree.Get(key)
}

// Put inserts or updates a key-value pair within the transaction.
func (tx *Tx) Put(key, value []byte) error {
	if !tx.active {
		return fmt.Errorf("transaction is not active")
	}
	return tx.db.tree.Put(key, value)
}

// Delete removes a key within the transaction.
func (tx *Tx) Delete(key []byte) (bool, error) {
	if !tx.active {
		return false, fmt.Errorf("transaction is not active")
	}
	return tx.db.tree.Delete(key)
}

// Commit commits the transaction.
// After this, all changes are durable.
func (tx *Tx) Commit() error {
	if !tx.active {
		return fmt.Errorf("transaction is not active")
	}

	tx.active = false
	return tx.db.tree.Commit()
}

// Rollback aborts the transaction.
// All changes are discarded.
// Safe to call multiple times (subsequent calls are no-ops).
func (tx *Tx) Rollback() error {
	if !tx.active {
		return nil // Already rolled back or committed, no-op
	}

	tx.active = false
	return tx.db.tree.Rollback()
}