package aussiedb

import "fmt"

// BTree is the B+ tree implementation.
//
// It coordinates the Pager (disk I/O) and WAL (durability) to provide
// a persistent, crash-safe key-value store.
type BTree struct {
	pager *Pager
	wal   *WAL

	// dirtyPages tracks pages modified in the current transaction.
	// We need to write these to the WAL before commit.
	dirtyPages map[PageID][]byte

	// inTransaction is true if we're inside a Begin/Commit block.
	inTransaction bool
}

// NewBTree creates a BTree using the given pager and WAL.
func NewBTree(pager *Pager, wal *WAL) *BTree {
	return &BTree{
		pager:      pager,
		wal:        wal,
		dirtyPages: make(map[PageID][]byte),
	}
}

// Get retrieves a value by key.
// Returns (value, true) if found, (nil, false) if not found.
func (t *BTree) Get(key []byte) ([]byte, bool, error) {
	// Find the leaf that would contain this key
	leaf, err := t.findLeaf(key)
	if err != nil {
		return nil, false, err
	}

	// Search within the leaf
	value, found := leaf.get(key)
	return value, found, nil
}

// readNode reads a node, checking dirty pages first.
// This ensures we see uncommitted changes within the same transaction.
func (t *BTree) readNode(pageID PageID) (*Node, error) {
	// Check if this page is dirty (modified in current transaction)
	if data, ok := t.dirtyPages[pageID]; ok {
		// Parse the dirty page data
		header := UnmarshalPageHeader(data)

		var n *Node
		if header.PageType == PageTypeLeaf {
			n = NewLeafNode(pageID)
			n.next = header.RightPtr
		} else {
			n = NewInternalNode(pageID)
		}

		numKeys := int(header.NumKeys)
		n.keys = make([][]byte, numKeys)

		if n.isLeaf {
			n.values = make([][]byte, numKeys)
		} else {
			n.children = make([]PageID, numKeys+1)
		}

		for i := 0; i < numKeys; i++ {
			slot := GetSlotEntry(data, i)

			key := make([]byte, slot.KeyLen)
			copy(key, data[slot.KeyOffset:slot.KeyOffset+slot.KeyLen])
			n.keys[i] = key

			if n.isLeaf {
				value := make([]byte, slot.ValLen)
				copy(value, data[slot.ValOffset:slot.ValOffset+slot.ValLen])
				n.values[i] = value
			} else {
				child := PageID(byteOrder.Uint64(data[slot.ValOffset:]))
				n.children[i] = child
			}
		}

		if !n.isLeaf && numKeys > 0 {
			n.children[numKeys] = header.RightPtr
		} else if !n.isLeaf && numKeys == 0 {
			n.children = []PageID{header.RightPtr}
		}

		return n, nil
	}

	// Not dirty, read from disk
	return t.pager.ReadNode(pageID)
}

// findLeaf traverses from root to the leaf node that would contain the key.
func (t *BTree) findLeaf(key []byte) (*Node, error) {
	// Start at the root
	node, err := t.readNode(t.pager.RootPageID())
	if err != nil {
		return nil, fmt.Errorf("failed to read root: %w", err)
	}

	// Navigate down until we hit a leaf
	for !node.isLeaf {
		// Find which child to follow
		childPageID := node.findChild(key)

		// Read the child node
		node, err = t.readNode(childPageID)
		if err != nil {
			return nil, fmt.Errorf("failed to read node %d: %w", childPageID, err)
		}
	}

	return node, nil
}

// Put inserts or updates a key-value pair.
func (t *BTree) Put(key, value []byte) error {
	if !t.inTransaction {
		return fmt.Errorf("must call Begin() before Put()")
	}

	// Find the path from root to the target leaf.
	// We need the full path because splits propagate upward.
	path, err := t.findPath(key)
	if err != nil {
		return err
	}

	// The leaf is the last node in the path
	leaf := path[len(path)-1]

	// Check if the key already exists (update case)
	_, found := leaf.search(key)
	if found {
		// Simple update - no structural changes
		leaf.put(key, value)
		return t.markDirty(leaf)
	}

	// Insert the key-value pair
	leaf.put(key, value)

	// Check if the leaf needs to split
	if !t.needsSplit(leaf) {
		// No split needed, just mark dirty and we're done
		return t.markDirty(leaf)
	}

	// Handle the split, potentially propagating up the tree
	return t.insertAndSplit(path, key, value)
}

// findPath returns the path from root to the leaf that would contain the key.
// The path includes all nodes from root (index 0) to leaf (last index).
func (t *BTree) findPath(key []byte) ([]*Node, error) {
	var path []*Node

	node, err := t.readNode(t.pager.RootPageID())
	if err != nil {
		return nil, fmt.Errorf("failed to read root: %w", err)
	}
	path = append(path, node)

	for !node.isLeaf {
		childPageID := node.findChild(key)
		node, err = t.readNode(childPageID)
		if err != nil {
			return nil, fmt.Errorf("failed to read node %d: %w", childPageID, err)
		}
		path = append(path, node)
	}

	return path, nil
}

// needsSplit checks if a node has exceeded its capacity.
// We calculate the actual byte usage to determine if we've exceeded page size.
func (t *BTree) needsSplit(n *Node) bool {
	// Calculate space used:
	// - Header: PageHeaderSize (18 bytes)
	// - Slot array: numKeys * SlotEntrySize (8 bytes each)
	// - Data area: sum of all keys + values (leaf) or keys + child pointers (internal)

	headerSpace := uint32(PageHeaderSize)
	slotSpace := uint32(n.numKeys() * SlotEntrySize)

	var dataSpace uint32
	for i := 0; i < n.numKeys(); i++ {
		dataSpace += uint32(len(n.keys[i]))
		if n.isLeaf {
			dataSpace += uint32(len(n.values[i]))
		} else {
			dataSpace += 8 // Child pointer size
		}
	}

	totalUsed := headerSpace + slotSpace + dataSpace

	// Leave some margin for safety (e.g., 90% full triggers split)
	maxUsage := uint32(PageSize * 90 / 100)

	return totalUsed > maxUsage
}

// insertAndSplit handles inserting when splits are needed.
// It walks up the path, splitting nodes as necessary.
func (t *BTree) insertAndSplit(path []*Node, key, value []byte) error {
	// Start from the leaf (end of path) and work up
	currentIndex := len(path) - 1
	currentNode := path[currentIndex]

	// Split the leaf
	newNode := t.pager.AllocateNode(true) // New leaf
	right, separator := currentNode.splitLeaf(newNode.pageID)

	// Copy the right node's data to our allocated node
	*newNode = *right
	newNode.pageID = right.pageID // Preserve the page ID we allocated

	// Mark both nodes dirty
	if err := t.markDirty(currentNode); err != nil {
		return err
	}
	if err := t.markDirty(newNode); err != nil {
		return err
	}

	// Now we need to insert the separator into the parent
	// Move up the tree
	for currentIndex > 0 {
		currentIndex--
		parent := path[currentIndex]

		// Find where to insert in the parent
		insertPos, _ := parent.search(separator)
		parent.insertChild(insertPos, separator, newNode.pageID)

		// Check if parent needs to split
		if !t.needsSplit(parent) {
			// No more splits needed
			return t.markDirty(parent)
		}

		// Parent needs to split too
		newParent := t.pager.AllocateNode(false) // New internal node
		var newSeparator []byte
		rightInternal, newSeparator := parent.splitInternal(newParent.pageID)

		*newParent = *rightInternal
		newParent.pageID = rightInternal.pageID

		if err := t.markDirty(parent); err != nil {
			return err
		}
		if err := t.markDirty(newParent); err != nil {
			return err
		}

		// The new separator and right node need to go into the next parent up
		separator = newSeparator
		newNode = newParent
	}

	// If we get here, we've split all the way up to the root.
	// We need to create a new root.
	return t.createNewRoot(path[0], separator, newNode)
}

// createNewRoot creates a new root when the old root splits.
func (t *BTree) createNewRoot(oldRoot *Node, separator []byte, rightChild *Node) error {
	// Allocate a new root page
	newRoot := t.pager.AllocateNode(false) // Internal node

	// The new root has one key (the separator) and two children
	// (the old root and the new right child)
	newRoot.keys = [][]byte{separator}
	newRoot.children = []PageID{oldRoot.pageID, rightChild.pageID}

	// Update the pager to point to the new root
	t.pager.SetRootPageID(newRoot.pageID)

	return t.markDirty(newRoot)
}

// markDirty records that a node has been modified and needs to be written.
func (t *BTree) markDirty(n *Node) error {
	// Serialize the node to a page buffer
	buf := make([]byte, PageSize)

	// We need to serialize the node - let's add a helper for this
	if err := t.serializeNode(n, buf); err != nil {
		return err
	}

	t.dirtyPages[n.pageID] = buf
	return nil
}

// serializeNode writes a node to a buffer (same logic as pager.WriteNode but without disk I/O)
func (t *BTree) serializeNode(n *Node, buf []byte) error {
	var pageType PageType
	if n.isLeaf {
		pageType = PageTypeLeaf
	} else {
		pageType = PageTypeInternal
	}

	dataOffset := uint16(PageSize)

	for i := 0; i < len(n.keys); i++ {
		key := n.keys[i]

		if n.isLeaf {
			value := n.values[i]

			dataOffset -= uint16(len(value))
			copy(buf[dataOffset:], value)
			valOffset := dataOffset

			dataOffset -= uint16(len(key))
			copy(buf[dataOffset:], key)
			keyOffset := dataOffset

			slot := SlotEntry{
				KeyOffset: keyOffset,
				KeyLen:    uint16(len(key)),
				ValOffset: valOffset,
				ValLen:    uint16(len(value)),
			}
			PutSlotEntry(buf, i, slot)
		} else {
			child := n.children[i]

			dataOffset -= 8
			byteOrder.PutUint64(buf[dataOffset:], uint64(child))
			childOffset := dataOffset

			dataOffset -= uint16(len(key))
			copy(buf[dataOffset:], key)
			keyOffset := dataOffset

			slot := SlotEntry{
				KeyOffset: keyOffset,
				KeyLen:    uint16(len(key)),
				ValOffset: childOffset,
				ValLen:    0,
			}
			PutSlotEntry(buf, i, slot)
		}
	}

	var rightPtr PageID
	if n.isLeaf {
		rightPtr = n.next
	} else if len(n.children) > 0 {
		rightPtr = n.children[len(n.children)-1]
	}

	slotArrayEnd := uint16(PageHeaderSize + len(n.keys)*SlotEntrySize)
	freeSpace := dataOffset - slotArrayEnd

	header := PageHeader{
		PageType:   pageType,
		Flags:      0,
		NumKeys:    uint16(len(n.keys)),
		FreeSpace:  freeSpace,
		DataOffset: dataOffset,
		RightPtr:   rightPtr,
	}
	MarshalPageHeader(&header, buf)

	return nil
}

// Begin starts a new transaction.
func (t *BTree) Begin() error {
	if t.inTransaction {
		return fmt.Errorf("transaction already in progress")
	}

	_, err := t.wal.Begin()
	if err != nil {
		return fmt.Errorf("failed to begin WAL transaction: %w", err)
	}

	t.inTransaction = true
	t.dirtyPages = make(map[PageID][]byte) // Clear any stale dirty pages
	return nil
}

// Commit commits the current transaction.
// This writes all dirty pages to the WAL, then to the main database.
func (t *BTree) Commit() error {
	if !t.inTransaction {
		return fmt.Errorf("no transaction in progress")
	}

	// Write all dirty pages to the WAL
	for pageID, data := range t.dirtyPages {
		if err := t.wal.LogPage(pageID, data); err != nil {
			return fmt.Errorf("failed to log page %d: %w", pageID, err)
		}
	}

	// Commit the WAL transaction
	if err := t.wal.Commit(); err != nil {
		return fmt.Errorf("failed to commit WAL: %w", err)
	}

	// Now write dirty pages to the main database file
	for pageID, data := range t.dirtyPages {
		if err := t.pager.writePage(pageID, data); err != nil {
			return fmt.Errorf("failed to write page %d: %w", pageID, err)
		}
	}

	// Write the meta page to persist root pointer and page count
	if err := t.pager.WriteMetaPage(); err != nil {
		return fmt.Errorf("failed to write meta page: %w", err)
	}

	// Sync the main database file
	if err := t.pager.file.Sync(); err != nil {
		return fmt.Errorf("failed to sync database: %w", err)
	}

	// Truncate the WAL (all changes are safely in main file now)
	if err := t.wal.Truncate(); err != nil {
		return fmt.Errorf("failed to truncate WAL: %w", err)
	}

	// Clear state
	t.inTransaction = false
	t.dirtyPages = make(map[PageID][]byte)

	return nil
}

// Rollback aborts the current transaction.
func (t *BTree) Rollback() error {
	if !t.inTransaction {
		return fmt.Errorf("no transaction in progress")
	}

	// Tell the WAL to rollback
	if err := t.wal.Rollback(); err != nil {
		return fmt.Errorf("failed to rollback WAL: %w", err)
	}

	// Discard dirty pages (they were never written to main file)
	t.inTransaction = false
	t.dirtyPages = make(map[PageID][]byte)

	return nil
}

// Delete removes a key from the tree.
// Returns true if the key was found and deleted, false if not found.
func (t *BTree) Delete(key []byte) (bool, error) {
	if !t.inTransaction {
		return false, fmt.Errorf("must call Begin() before Delete()")
	}

	// Find the leaf containing the key
	leaf, err := t.findLeaf(key)
	if err != nil {
		return false, err
	}

	// Try to delete from the leaf
	deleted := leaf.delete(key)
	if !deleted {
		return false, nil // Key not found
	}

	// Mark the leaf as dirty
	if err := t.markDirty(leaf); err != nil {
		return false, err
	}

	// Note: A full implementation would check if the leaf is now
	// underfull and needs to merge with a sibling or redistribute keys.
	// We're skipping that for now to keep things simpler.

	return true, nil
}