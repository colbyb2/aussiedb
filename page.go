package aussiedb

import (
	"encoding/binary"
)

// We use little-endian byte order throughout. This is arbitrary - we just
// need to be consistent. Little-endian matches x86/ARM architectures, so
// it's marginally more efficient on most machines (no byte swapping needed
// when using unsafe tricks, though we won't do that).
var byteOrder = binary.LittleEndian

const (
	// PageSize is 4KB - this matches the OS virtual memory page size
	// and typical disk block size. When you read/write in 4KB chunks,
	// you're working WITH the hardware, not against it.
	PageSize = 4096

	// Magic number - arbitrary bytes that identify "this is an aussiedb file"
	// If you open a random file and these bytes aren't at the start,
	// you know it's not your database. Helps catch corruption early.
	MagicNumber = 0x61757373 // "auss" in hex (ASCII: a=61, u=75, s=73, s=73)

	// Version lets us change the file format later without breaking
	// existing databases. On open, we check: "do I know how to read
	// version N?" If not, fail gracefully instead of corrupting data.
	Version = 1
)

// PageType identifies what kind of data a page holds.
// This is stored in the page header so when we read a page from disk,
// we know how to interpret the bytes that follow.
type PageType uint8

// PageID is how we reference pages. It's just the page number.
// Page 0 is at byte offset 0, page 1 at offset 4096, page N at offset N*4096.
// Using a type alias instead of raw uint64 makes the code self-documenting
// and lets the compiler catch mistakes like passing a byte offset where
// a page ID was expected.
type PageID uint64

const (
	// InvalidPageID represents a null pointer - "this points nowhere"
	// Used for things like "this leaf has no next sibling" or
	// "the free list is empty"
	InvalidPageID PageID = 0
)

const (
	// PageTypeMeta is the first page (page 0) - contains database metadata
	// like root node location, free list head, WAL position, etc.
	PageTypeMeta PageType = iota + 1

	// PageTypeInternal is a B+ tree internal node - contains keys and
	// child page pointers, but NO values. It's purely for navigation.
	PageTypeInternal

	// PageTypeLeaf is a B+ tree leaf node - contains actual key-value
	// pairs. This is where your data actually lives.
	PageTypeLeaf

	// PageTypeFreeList tracks which pages are unused and available
	// for allocation. When you delete data, pages go here.
	PageTypeFreeList

	// PageTypeOverflow handles values too large to fit in a leaf page.
	// The leaf stores a pointer to an overflow page chain instead.
	PageTypeOverflow
)

// PageHeader is the fixed-size header at the start of every page.
// Total size: 18 bytes (we'll pad to a nice boundary later if needed)
//
// Layout in bytes:
// [0:1]   - PageType (1 byte)
// [1:2]   - Flags (1 byte) - reserved for future use
// [2:4]   - NumKeys (2 bytes) - number of keys in this node
// [4:6]   - FreeSpace (2 bytes) - bytes of free space remaining
// [6:8]   - DataOffset (2 bytes) - where the data area starts (grows backward)
// [8:16]  - RightPtr (8 bytes) - for internal: rightmost child; for leaf: next leaf
// [16:18] - Reserved (2 bytes) - alignment padding / future use
type PageHeader struct {
	PageType   PageType // What kind of page is this?
	Flags      uint8    // Reserved for future flags (e.g., "is dirty", "is root")
	NumKeys    uint16   // How many keys are stored in this page
	FreeSpace  uint16   // How many bytes are available for new data
	DataOffset uint16   // Offset where data area begins (grows from end backward)
	RightPtr   PageID   // Overloaded: internal=rightmost child, leaf=next leaf pointer
	Reserved   uint16   // Padding for alignment
}

// PageHeaderSize is the fixed size of the header in bytes.
// We calculate this explicitly rather than using unsafe.Sizeof because
// we need to control the exact on-disk format.
const PageHeaderSize = 18

// SlotEntry describes where a key (and value/child pointer) lives in the page.
// The slot array is kept sorted by key, but the actual data in the data area
// is NOT sorted - it's just appended. This lets us maintain sorted order
// by only moving small slot entries instead of large key-value blobs.
//
// Layout in bytes:
// [0:2] - KeyOffset (2 bytes) - where the key starts in the page
// [2:4] - KeyLen (2 bytes) - length of the key in bytes
// [4:6] - ValOffset (2 bytes) - where the value starts (leaf) or child PageID position (internal)
// [6:8] - ValLen (2 bytes) - length of the value (leaf only; 0 for internal nodes)
type SlotEntry struct {
	KeyOffset uint16 // Offset from start of page to key data
	KeyLen    uint16 // Length of key in bytes
	ValOffset uint16 // Offset from start of page to value data
	ValLen    uint16 // Length of value in bytes (0 for internal nodes)
}

// SlotEntrySize is the fixed size of each slot entry.
const SlotEntrySize = 8

// MarshalPageHeader writes a PageHeader to a byte slice.
// The slice must be at least PageHeaderSize bytes.
// "Marshal" is Go convention for "serialize to bytes".
func MarshalPageHeader(h *PageHeader, buf []byte) {
	buf[0] = byte(h.PageType)
	buf[1] = h.Flags
	byteOrder.PutUint16(buf[2:4], h.NumKeys)
	byteOrder.PutUint16(buf[4:6], h.FreeSpace)
	byteOrder.PutUint16(buf[6:8], h.DataOffset)
	byteOrder.PutUint64(buf[8:16], uint64(h.RightPtr))
	byteOrder.PutUint16(buf[16:18], h.Reserved)
}

// UnmarshalPageHeader reads a PageHeader from a byte slice.
// "Unmarshal" is Go convention for "deserialize from bytes".
func UnmarshalPageHeader(buf []byte) PageHeader {
	return PageHeader{
		PageType:   PageType(buf[0]),
		Flags:      buf[1],
		NumKeys:    byteOrder.Uint16(buf[2:4]),
		FreeSpace:  byteOrder.Uint16(buf[4:6]),
		DataOffset: byteOrder.Uint16(buf[6:8]),
		RightPtr:   PageID(byteOrder.Uint64(buf[8:16])),
		Reserved:   byteOrder.Uint16(buf[16:18]),
	}
}

// MarshalSlotEntry writes a SlotEntry to a byte slice.
func MarshalSlotEntry(s *SlotEntry, buf []byte) {
	byteOrder.PutUint16(buf[0:2], s.KeyOffset)
	byteOrder.PutUint16(buf[2:4], s.KeyLen)
	byteOrder.PutUint16(buf[4:6], s.ValOffset)
	byteOrder.PutUint16(buf[6:8], s.ValLen)
}

// UnmarshalSlotEntry reads a SlotEntry from a byte slice.
func UnmarshalSlotEntry(buf []byte) SlotEntry {
	return SlotEntry{
		KeyOffset: byteOrder.Uint16(buf[0:2]),
		KeyLen:    byteOrder.Uint16(buf[2:4]),
		ValOffset: byteOrder.Uint16(buf[4:6]),
		ValLen:    byteOrder.Uint16(buf[6:8]),
	}
}

// GetSlotEntry reads the nth slot entry from a page buffer.
// Slots start immediately after the page header.
func GetSlotEntry(pageBuf []byte, index int) SlotEntry {
	offset := PageHeaderSize + (index * SlotEntrySize)
	return UnmarshalSlotEntry(pageBuf[offset:])
}

// PutSlotEntry writes a slot entry at the nth position in a page buffer.
func PutSlotEntry(pageBuf []byte, index int, slot SlotEntry) {
	offset := PageHeaderSize + (index * SlotEntrySize)
	MarshalSlotEntry(&slot, pageBuf[offset:])
}