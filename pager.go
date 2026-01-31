package aussiedb

import (
	"errors"
	"fmt"
	"os"
)

// Common errors
var (
	ErrInvalidDatabase = errors.New("invalid database file")
	ErrVersionMismatch = errors.New("database version mismatch")
)

// Pager handles reading and writing pages to/from the database file.
//
// It's the I/O layer - everything that touches disk goes through here.
// This gives us a single place to add caching, locking, and WAL integration later.
type Pager struct {
	file     *os.File // The open database file
	pageSize uint32   // Page size in bytes (typically 4096)
	numPages uint64   // Total number of pages in the file

	// Meta page info (cached from page 0)
	rootPageID     PageID // Which page is the B+ tree root
	freeListHeadID PageID // Head of the free page list
}

// MetaPage represents the contents of page 0.
// This is the "header" of the database file - contains pointers to
// everything else and gets updated on every transaction commit.
//
// Layout (48 bytes, rest of page is reserved for future use):
// [0:4]   - Magic number (identifies this as an AussieDB file)
// [4:8]   - Version number
// [8:12]  - Page size
// [12:16] - Reserved/padding
// [16:24] - Total page count
// [24:32] - Root page ID (where the B+ tree starts)
// [32:40] - Free list head page ID
// [40:48] - Reserved for future use (e.g., WAL position)
type MetaPage struct {
	Magic        uint32
	Version      uint32
	PageSize     uint32
	Reserved1    uint32
	PageCount    uint64
	RootPageID   PageID
	FreeListHead PageID
	Reserved2    uint64
}

const MetaPageSize = 48

// MarshalMetaPage writes a MetaPage to a byte slice.
func MarshalMetaPage(m *MetaPage, buf []byte) {
	byteOrder.PutUint32(buf[0:4], m.Magic)
	byteOrder.PutUint32(buf[4:8], m.Version)
	byteOrder.PutUint32(buf[8:12], m.PageSize)
	byteOrder.PutUint32(buf[12:16], m.Reserved1)
	byteOrder.PutUint64(buf[16:24], m.PageCount)
	byteOrder.PutUint64(buf[24:32], uint64(m.RootPageID))
	byteOrder.PutUint64(buf[32:40], uint64(m.FreeListHead))
	byteOrder.PutUint64(buf[40:48], m.Reserved2)
}

// UnmarshalMetaPage reads a MetaPage from a byte slice.
func UnmarshalMetaPage(buf []byte) MetaPage {
	return MetaPage{
		Magic:        byteOrder.Uint32(buf[0:4]),
		Version:      byteOrder.Uint32(buf[4:8]),
		PageSize:     byteOrder.Uint32(buf[8:12]),
		Reserved1:    byteOrder.Uint32(buf[12:16]),
		PageCount:    byteOrder.Uint64(buf[16:24]),
		RootPageID:   PageID(byteOrder.Uint64(buf[24:32])),
		FreeListHead: PageID(byteOrder.Uint64(buf[32:40])),
		Reserved2:    byteOrder.Uint64(buf[40:48]),
	}
}

// OpenPager opens an existing database file or creates a new one.
//
// If the file doesn't exist, it creates a new database with:
//   - Page 0: Meta page
//   - Page 1: Empty leaf node (the initial root)
//
// If the file exists, it validates the magic number and version,
// then loads the meta page to find the root and free list.
func OpenPager(path string) (*Pager, error) {
	// Try to open existing file first
	file, err := os.OpenFile(path, os.O_RDWR, 0644)
	if os.IsNotExist(err) {
		// File doesn't exist, create new database
		return createNewDatabase(path)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to open database: %w", err)
	}

	// File exists, validate and load it
	return openExistingDatabase(file)
}

// createNewDatabase initializes a brand new database file.
func createNewDatabase(path string) (*Pager, error) {
	// Create the file
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return nil, fmt.Errorf("failed to create database: %w", err)
	}

	p := &Pager{
		file:     file,
		pageSize: PageSize,
		numPages: 2, // Meta page + initial root
	}

	// Initialize meta page (page 0)
	meta := MetaPage{
		Magic:        MagicNumber,
		Version:      Version,
		PageSize:     PageSize,
		PageCount:    2,
		RootPageID:   1, // Root starts at page 1
		FreeListHead: InvalidPageID,
	}

	metaBuf := make([]byte, PageSize)
	MarshalMetaPage(&meta, metaBuf)
	if err := p.writePage(0, metaBuf); err != nil {
		file.Close()
		os.Remove(path)
		return nil, fmt.Errorf("failed to write meta page: %w", err)
	}

	// Initialize root node (page 1) as an empty leaf
	root := NewLeafNode(1)
	if err := p.WriteNode(root); err != nil {
		file.Close()
		os.Remove(path)
		return nil, fmt.Errorf("failed to write root node: %w", err)
	}

	// Sync to ensure everything is on disk
	if err := file.Sync(); err != nil {
		file.Close()
		os.Remove(path)
		return nil, fmt.Errorf("failed to sync database: %w", err)
	}

	p.rootPageID = 1
	p.freeListHeadID = InvalidPageID

	return p, nil
}

// openExistingDatabase validates and opens an existing database file.
func openExistingDatabase(file *os.File) (*Pager, error) {
	// Read meta page
	metaBuf := make([]byte, PageSize)
	if _, err := file.ReadAt(metaBuf, 0); err != nil {
		file.Close()
		return nil, fmt.Errorf("failed to read meta page: %w", err)
	}

	meta := UnmarshalMetaPage(metaBuf)

	// Validate magic number
	if meta.Magic != MagicNumber {
		file.Close()
		return nil, ErrInvalidDatabase
	}

	// Validate version
	if meta.Version != Version {
		file.Close()
		return nil, fmt.Errorf("%w: file version %d, expected %d",
			ErrVersionMismatch, meta.Version, Version)
	}

	return &Pager{
		file:           file,
		pageSize:       meta.PageSize,
		numPages:       meta.PageCount,
		rootPageID:     meta.RootPageID,
		freeListHeadID: meta.FreeListHead,
	}, nil
}

// Close closes the database file.
func (p *Pager) Close() error {
	if p.file != nil {
		return p.file.Close()
	}
	return nil
}

// readPage reads a page from disk into the provided buffer.
// The buffer must be at least PageSize bytes.
func (p *Pager) readPage(pageID PageID, buf []byte) error {
	offset := int64(pageID) * int64(p.pageSize)
	_, err := p.file.ReadAt(buf, offset)
	return err
}

// writePage writes a page buffer to disk.
// The buffer must be exactly PageSize bytes.
func (p *Pager) writePage(pageID PageID, buf []byte) error {
	offset := int64(pageID) * int64(p.pageSize)
	_, err := p.file.WriteAt(buf, offset)
	return err
}

// allocatePage returns a new page ID.
// For now, this just appends to the file. Later we'll check the free list first.
func (p *Pager) allocatePage() PageID {
	pageID := PageID(p.numPages)
	p.numPages++
	return pageID
}

// RootPageID returns the page ID of the B+ tree root.
func (p *Pager) RootPageID() PageID {
	return p.rootPageID
}

// SetRootPageID updates the root page ID.
// This happens when the root splits and we create a new root.
func (p *Pager) SetRootPageID(pageID PageID) {
	p.rootPageID = pageID
}

// WriteMetaPage persists the current meta information to page 0.
func (p *Pager) WriteMetaPage() error {
	meta := MetaPage{
		Magic:        MagicNumber,
		Version:      Version,
		PageSize:     uint32(p.pageSize),
		PageCount:    p.numPages,
		RootPageID:   p.rootPageID,
		FreeListHead: p.freeListHeadID,
	}

	buf := make([]byte, p.pageSize)
	MarshalMetaPage(&meta, buf)

	return p.writePage(0, buf)
}

// WriteNode serializes a node and writes it to disk.
//
// Page layout for a node:
// [0:18]     - PageHeader
// [18:...]   - Slot array (grows forward)
// [...:4096] - Data area (grows backward from end of page)
func (p *Pager) WriteNode(n *Node) error {
	buf := make([]byte, p.pageSize)

	// Determine page type
	var pageType PageType
	if n.isLeaf {
		pageType = PageTypeLeaf
	} else {
		pageType = PageTypeInternal
	}

	// We'll fill in the header after we know the final data offset
	// Start writing data from the end of the page, working backward
	dataOffset := uint16(p.pageSize)

	// Write each key-value (leaf) or key-child (internal) pair
	for i := 0; i < len(n.keys); i++ {
		key := n.keys[i]

		if n.isLeaf {
			value := n.values[i]

			// Write value first (remember, we're going backward)
			dataOffset -= uint16(len(value))
			copy(buf[dataOffset:], value)
			valOffset := dataOffset

			// Write key
			dataOffset -= uint16(len(key))
			copy(buf[dataOffset:], key)
			keyOffset := dataOffset

			// Write slot entry
			slot := SlotEntry{
				KeyOffset: keyOffset,
				KeyLen:    uint16(len(key)),
				ValOffset: valOffset,
				ValLen:    uint16(len(value)),
			}
			PutSlotEntry(buf, i, slot)
		} else {
			// Internal node: write child pointer and key
			child := n.children[i]

			// Write child pointer (8 bytes)
			dataOffset -= 8
			byteOrder.PutUint64(buf[dataOffset:], uint64(child))
			childOffset := dataOffset

			// Write key
			dataOffset -= uint16(len(key))
			copy(buf[dataOffset:], key)
			keyOffset := dataOffset

			// Write slot entry (ValOffset points to child pointer)
			slot := SlotEntry{
				KeyOffset: keyOffset,
				KeyLen:    uint16(len(key)),
				ValOffset: childOffset,
				ValLen:    0, // Internal nodes don't use ValLen
			}
			PutSlotEntry(buf, i, slot)
		}
	}

	// For internal nodes, store the rightmost child in the header's RightPtr
	var rightPtr PageID
	if n.isLeaf {
		rightPtr = n.next // For leaves, RightPtr is next leaf pointer
	} else if len(n.children) > 0 {
		rightPtr = n.children[len(n.children)-1] // Rightmost child
	}

	// Calculate free space
	slotArrayEnd := uint16(PageHeaderSize + len(n.keys)*SlotEntrySize)
	freeSpace := dataOffset - slotArrayEnd

	// Now write the header
	header := PageHeader{
		PageType:   pageType,
		Flags:      0,
		NumKeys:    uint16(len(n.keys)),
		FreeSpace:  freeSpace,
		DataOffset: dataOffset,
		RightPtr:   rightPtr,
	}
	MarshalPageHeader(&header, buf)

	return p.writePage(n.pageID, buf)
}

// ReadNode reads a page from disk and deserializes it into a Node.
func (p *Pager) ReadNode(pageID PageID) (*Node, error) {
	buf := make([]byte, p.pageSize)
	if err := p.readPage(pageID, buf); err != nil {
		return nil, fmt.Errorf("failed to read page %d: %w", pageID, err)
	}

	header := UnmarshalPageHeader(buf)

	// Create the appropriate node type
	var n *Node
	if header.PageType == PageTypeLeaf {
		n = NewLeafNode(pageID)
		n.next = header.RightPtr // For leaves, RightPtr is next pointer
	} else if header.PageType == PageTypeInternal {
		n = NewInternalNode(pageID)
	} else {
		return nil, fmt.Errorf("unexpected page type: %d", header.PageType)
	}

	// Read all the slots and extract keys/values/children
	numKeys := int(header.NumKeys)
	n.keys = make([][]byte, numKeys)

	if n.isLeaf {
		n.values = make([][]byte, numKeys)
	} else {
		// Internal nodes have numKeys+1 children
		n.children = make([]PageID, numKeys+1)
	}

	for i := 0; i < numKeys; i++ {
		slot := GetSlotEntry(buf, i)

		// Extract key
		key := make([]byte, slot.KeyLen)
		copy(key, buf[slot.KeyOffset:slot.KeyOffset+slot.KeyLen])
		n.keys[i] = key

		if n.isLeaf {
			// Extract value
			value := make([]byte, slot.ValLen)
			copy(value, buf[slot.ValOffset:slot.ValOffset+slot.ValLen])
			n.values[i] = value
		} else {
			// Extract child pointer
			child := PageID(byteOrder.Uint64(buf[slot.ValOffset:]))
			n.children[i] = child
		}
	}

	// For internal nodes, get the rightmost child from the header
	if !n.isLeaf && numKeys > 0 {
		n.children[numKeys] = header.RightPtr
	} else if !n.isLeaf && numKeys == 0 {
		// Edge case: internal node with no keys has one child
		n.children = []PageID{header.RightPtr}
	}

	return n, nil
}

// AllocateNode creates a new node with a fresh page ID.
// The node is not written to disk yet - caller must call WriteNode.
func (p *Pager) AllocateNode(isLeaf bool) *Node {
	pageID := p.allocatePage()
	if isLeaf {
		return NewLeafNode(pageID)
	}
	return NewInternalNode(pageID)
}