package aussiedb

import (
	"errors"
	"fmt"
	"hash/crc32"
	"os"
)

// WAL errors
var (
	ErrWALCorrupted = errors.New("WAL file is corrupted")
	ErrTxnNotActive = errors.New("no active transaction")
)

// RecordType identifies what kind of WAL record this is.
type RecordType uint8

const (
	// RecordBegin marks the start of a transaction.
	RecordBegin RecordType = iota + 1

	// RecordPage contains a full page image (before or after modification).
	// We store the full page so recovery is simple: just write it back.
	RecordPage

	// RecordCommit marks a transaction as successfully completed.
	// Once this is on disk, the transaction is durable.
	RecordCommit

	// RecordRollback marks a transaction as aborted.
	RecordRollback

	// RecordCheckpoint marks a point where all previous transactions
	// have been flushed to the main database file.
	RecordCheckpoint
)

// WALHeader is at the start of the WAL file.
// It identifies the file and tracks the current state.
type WALHeader struct {
	Magic   uint32 // Different from DB magic, identifies WAL file
	Version uint32 // WAL format version
}

const (
	WALMagic      = 0x57414C21 // "WAL!" in hex
	WALVersion    = 1
	WALHeaderSize = 8
)

// RecordHeader precedes every record in the WAL.
//
// Layout (17 bytes):
// [0:4]  - CRC32 checksum of the entire record (header + payload)
// [4:5]  - Record type
// [5:13] - Transaction ID
// [13:17] - Payload length
type RecordHeader struct {
	Checksum  uint32
	Type      RecordType
	TxnID     uint64
	PayloadLen uint32
}

const RecordHeaderSize = 17

// PageRecord is the payload for RecordPage entries.
// It stores a full page image.
type PageRecord struct {
	PageID PageID
	Data   []byte // Full page (4096 bytes)
}

// WAL (Write-Ahead Log) provides durability and atomicity.
//
// All modifications go through the WAL:
// 1. Begin a transaction
// 2. Log each page modification (full page image)
// 3. Commit the transaction
// 4. Apply changes to the main database file
//
// On crash recovery, we replay committed transactions and
// discard uncommitted ones.
type WAL struct {
	file       *os.File
	nextTxnID  uint64 // Next transaction ID to assign
	activeTxn  uint64 // Currently active transaction (0 if none)
	fileOffset int64  // Current write position in the file
}

// marshalRecordHeader writes a RecordHeader to a byte slice.
func marshalRecordHeader(h *RecordHeader, buf []byte) {
	byteOrder.PutUint32(buf[0:4], h.Checksum)
	buf[4] = byte(h.Type)
	byteOrder.PutUint64(buf[5:13], h.TxnID)
	byteOrder.PutUint32(buf[13:17], h.PayloadLen)
}

// unmarshalRecordHeader reads a RecordHeader from a byte slice.
func unmarshalRecordHeader(buf []byte) RecordHeader {
	return RecordHeader{
		Checksum:   byteOrder.Uint32(buf[0:4]),
		Type:       RecordType(buf[4]),
		TxnID:      byteOrder.Uint64(buf[5:13]),
		PayloadLen: byteOrder.Uint32(buf[13:17]),
	}
}

// computeChecksum calculates CRC32 for a record.
// We checksum everything except the checksum field itself.
func computeChecksum(header *RecordHeader, payload []byte) uint32 {
	crc := crc32.NewIEEE()

	// Write header fields (excluding checksum)
	buf := make([]byte, 13) // Type(1) + TxnID(8) + PayloadLen(4)
	buf[0] = byte(header.Type)
	byteOrder.PutUint64(buf[1:9], header.TxnID)
	byteOrder.PutUint32(buf[9:13], header.PayloadLen)
	crc.Write(buf)

	// Write payload
	if len(payload) > 0 {
		crc.Write(payload)
	}

	return crc.Sum32()
}

// OpenWAL opens or creates a WAL file.
func OpenWAL(path string) (*WAL, error) {
	// Try to open existing WAL
	file, err := os.OpenFile(path, os.O_RDWR, 0644)
	if os.IsNotExist(err) {
		return createNewWAL(path)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to open WAL: %w", err)
	}

	return openExistingWAL(file)
}

// createNewWAL initializes a new WAL file.
func createNewWAL(path string) (*WAL, error) {
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return nil, fmt.Errorf("failed to create WAL: %w", err)
	}

	// Write WAL header
	header := make([]byte, WALHeaderSize)
	byteOrder.PutUint32(header[0:4], WALMagic)
	byteOrder.PutUint32(header[4:8], WALVersion)

	if _, err := file.Write(header); err != nil {
		file.Close()
		os.Remove(path)
		return nil, fmt.Errorf("failed to write WAL header: %w", err)
	}

	if err := file.Sync(); err != nil {
		file.Close()
		os.Remove(path)
		return nil, fmt.Errorf("failed to sync WAL: %w", err)
	}

	return &WAL{
		file:       file,
		nextTxnID:  1,
		activeTxn:  0,
		fileOffset: WALHeaderSize,
	}, nil
}

// openExistingWAL opens and validates an existing WAL file.
func openExistingWAL(file *os.File) (*WAL, error) {
	// Read and validate header
	header := make([]byte, WALHeaderSize)
	if _, err := file.ReadAt(header, 0); err != nil {
		file.Close()
		return nil, fmt.Errorf("failed to read WAL header: %w", err)
	}

	magic := byteOrder.Uint32(header[0:4])
	version := byteOrder.Uint32(header[4:8])

	if magic != WALMagic {
		file.Close()
		return nil, ErrWALCorrupted
	}
	if version != WALVersion {
		file.Close()
		return nil, fmt.Errorf("unsupported WAL version: %d", version)
	}

	// Find the end of the file and highest txn ID
	stat, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, err
	}

	wal := &WAL{
		file:       file,
		nextTxnID:  1,
		fileOffset: stat.Size(),
	}

	// Scan to find the highest transaction ID
	// (We'll do proper recovery later)
	highestTxn, err := wal.scanForHighestTxnID()
	if err != nil {
		file.Close()
		return nil, err
	}
	wal.nextTxnID = highestTxn + 1

	return wal, nil
}

// scanForHighestTxnID reads through the WAL to find the highest transaction ID.
func (w *WAL) scanForHighestTxnID() (uint64, error) {
	var highest uint64 = 0
	offset := int64(WALHeaderSize)

	headerBuf := make([]byte, RecordHeaderSize)

	for {
		_, err := w.file.ReadAt(headerBuf, offset)
		if err != nil {
			// End of file or read error - we're done
			break
		}

		header := unmarshalRecordHeader(headerBuf)

		// Basic sanity check
		if header.Type < RecordBegin || header.Type > RecordCheckpoint {
			break // Corrupted or end of valid data
		}

		if header.TxnID > highest {
			highest = header.TxnID
		}

		// Move to next record
		offset += int64(RecordHeaderSize) + int64(header.PayloadLen)
	}

	return highest, nil
}

// Close closes the WAL file.
func (w *WAL) Close() error {
	if w.file != nil {
		return w.file.Close()
	}
	return nil
}

// writeRecord writes a single record to the WAL.
// This is the low-level write - it handles checksum and serialization.
func (w *WAL) writeRecord(recType RecordType, txnID uint64, payload []byte) error {
	header := RecordHeader{
		Type:       recType,
		TxnID:      txnID,
		PayloadLen: uint32(len(payload)),
	}

	// Compute checksum over header fields + payload
	header.Checksum = computeChecksum(&header, payload)

	// Serialize header
	headerBuf := make([]byte, RecordHeaderSize)
	marshalRecordHeader(&header, headerBuf)

	// Write header + payload
	if _, err := w.file.WriteAt(headerBuf, w.fileOffset); err != nil {
		return fmt.Errorf("failed to write record header: %w", err)
	}

	if len(payload) > 0 {
		if _, err := w.file.WriteAt(payload, w.fileOffset+RecordHeaderSize); err != nil {
			return fmt.Errorf("failed to write record payload: %w", err)
		}
	}

	w.fileOffset += int64(RecordHeaderSize) + int64(len(payload))
	return nil
}

// Begin starts a new transaction.
// Returns the transaction ID.
func (w *WAL) Begin() (uint64, error) {
	if w.activeTxn != 0 {
		return 0, fmt.Errorf("transaction %d already active", w.activeTxn)
	}

	txnID := w.nextTxnID
	w.nextTxnID++

	if err := w.writeRecord(RecordBegin, txnID, nil); err != nil {
		return 0, err
	}

	// Sync to ensure BEGIN is durable before we proceed
	if err := w.file.Sync(); err != nil {
		return 0, fmt.Errorf("failed to sync WAL: %w", err)
	}

	w.activeTxn = txnID
	return txnID, nil
}

// LogPage logs a page write to the WAL.
// The full page data is stored so we can replay it during recovery.
func (w *WAL) LogPage(pageID PageID, data []byte) error {
	if w.activeTxn == 0 {
		return ErrTxnNotActive
	}

	// Payload: PageID (8 bytes) + page data
	payload := make([]byte, 8+len(data))
	byteOrder.PutUint64(payload[0:8], uint64(pageID))
	copy(payload[8:], data)

	return w.writeRecord(RecordPage, w.activeTxn, payload)
}

// Commit commits the current transaction.
// After this returns successfully, the transaction is durable.
func (w *WAL) Commit() error {
	if w.activeTxn == 0 {
		return ErrTxnNotActive
	}

	if err := w.writeRecord(RecordCommit, w.activeTxn, nil); err != nil {
		return err
	}

	// Sync is critical here - the transaction isn't durable until
	// the COMMIT record is on disk
	if err := w.file.Sync(); err != nil {
		return fmt.Errorf("failed to sync WAL on commit: %w", err)
	}

	w.activeTxn = 0
	return nil
}

// Rollback aborts the current transaction.
func (w *WAL) Rollback() error {
	if w.activeTxn == 0 {
		return ErrTxnNotActive
	}

	if err := w.writeRecord(RecordRollback, w.activeTxn, nil); err != nil {
		return err
	}

	if err := w.file.Sync(); err != nil {
		return fmt.Errorf("failed to sync WAL on rollback: %w", err)
	}

	w.activeTxn = 0
	return nil
}

// RecoveryAction represents what to do with a page during recovery.
type RecoveryAction struct {
	PageID PageID
	Data   []byte
}

// Recover reads the WAL and returns the page writes from committed transactions.
// The caller should apply these writes to the main database file.
//
// Recovery algorithm:
// 1. Scan all records, grouping page writes by transaction ID
// 2. Note which transactions have COMMIT records
// 3. Return only page writes from committed transactions
func (w *WAL) Recover() ([]RecoveryAction, error) {
	// Map from txnID to list of page writes
	txnPages := make(map[uint64][]RecoveryAction)

	// Set of committed transaction IDs
	committed := make(map[uint64]bool)

	// Set of rolled back transaction IDs
	rolledBack := make(map[uint64]bool)

	// Scan all records
	offset := int64(WALHeaderSize)
	headerBuf := make([]byte, RecordHeaderSize)

	for {
		// Read record header
		_, err := w.file.ReadAt(headerBuf, offset)
		if err != nil {
			break // End of file
		}

		header := unmarshalRecordHeader(headerBuf)

		// Validate record type
		if header.Type < RecordBegin || header.Type > RecordCheckpoint {
			break // Invalid record, stop here
		}

		// Read payload if present
		var payload []byte
		if header.PayloadLen > 0 {
			payload = make([]byte, header.PayloadLen)
			if _, err := w.file.ReadAt(payload, offset+RecordHeaderSize); err != nil {
				break // Can't read payload, stop here
			}

			// Verify checksum
			expectedChecksum := computeChecksum(&header, payload)
			if header.Checksum != expectedChecksum {
				break // Corrupted record, stop here
			}
		} else {
			// Verify checksum for records without payload
			expectedChecksum := computeChecksum(&header, nil)
			if header.Checksum != expectedChecksum {
				break
			}
		}

		// Process record based on type
		switch header.Type {
		case RecordBegin:
			// Start tracking this transaction
			txnPages[header.TxnID] = []RecoveryAction{}

		case RecordPage:
			// Parse the page record
			pageID := PageID(byteOrder.Uint64(payload[0:8]))
			pageData := make([]byte, len(payload)-8)
			copy(pageData, payload[8:])

			// Add to this transaction's page list
			txnPages[header.TxnID] = append(txnPages[header.TxnID], RecoveryAction{
				PageID: pageID,
				Data:   pageData,
			})

		case RecordCommit:
			committed[header.TxnID] = true

		case RecordRollback:
			rolledBack[header.TxnID] = true

		case RecordCheckpoint:
			// For now, we ignore checkpoints
			// In a full implementation, we'd use these to skip
			// already-applied transactions
		}

		// Move to next record
		offset += int64(RecordHeaderSize) + int64(header.PayloadLen)
	}

	// Collect page writes from committed transactions only
	var actions []RecoveryAction
	for txnID, pages := range txnPages {
		if committed[txnID] && !rolledBack[txnID] {
			actions = append(actions, pages...)
		}
	}

	return actions, nil
}

// Truncate clears the WAL after a successful checkpoint.
// This should only be called when all committed transactions
// have been applied to the main database file.
func (w *WAL) Truncate() error {
	// Truncate file to just the header
	if err := w.file.Truncate(WALHeaderSize); err != nil {
		return fmt.Errorf("failed to truncate WAL: %w", err)
	}

	w.fileOffset = WALHeaderSize
	w.activeTxn = 0

	return w.file.Sync()
}