package aussiedb

// Node represents a B+ tree node loaded into memory.
//
// This is our "working" representation - easier to manipulate than raw bytes.
// When we read a page from disk, we deserialize it into a Node.
// When we're done modifying it, we serialize it back to a page buffer.
//
// Design decision: We store keys and values as byte slices rather than
// strings. This keeps us generic - the database doesn't care what your
// keys/values contain. They're just bytes. The user can store strings,
// integers, protobufs, JSON, whatever.
type Node struct {
	// pageID is which page this node lives in (needed when writing back)
	pageID PageID

	// isLeaf distinguishes leaf nodes (hold key-value pairs) from
	// internal nodes (hold keys and child pointers)
	isLeaf bool

	// keys holds all keys in this node, in sorted order.
	// For leaf nodes: these are the actual keys for each key-value pair
	// For internal nodes: these are separator keys for navigation
	keys [][]byte

	// values holds the values for leaf nodes only.
	// values[i] corresponds to keys[i].
	// For internal nodes, this is nil - they use children instead.
	values [][]byte

	// children holds child page pointers for internal nodes only.
	// len(children) == len(keys) + 1 (one more child than keys)
	//
	// The relationship is:
	//   children[0] = subtree with keys < keys[0]
	//   children[1] = subtree with keys >= keys[0] and < keys[1]
	//   children[2] = subtree with keys >= keys[1] and < keys[2]
	//   ...and so on
	//
	// For leaf nodes, this is nil.
	children []PageID

	// next points to the next leaf node (for leaf nodes only).
	// This enables efficient range scans - just follow the chain.
	// For internal nodes, this is InvalidPageID.
	next PageID

	// prev points to the previous leaf node (for leaf nodes only).
	// Useful for reverse iteration and some split/merge operations.
	prev PageID
}

// NewLeafNode creates a new empty leaf node.
func NewLeafNode(pageID PageID) *Node {
	return &Node{
		pageID: pageID,
		isLeaf: true,
		keys:   make([][]byte, 0),
		values: make([][]byte, 0),
		next:   InvalidPageID,
		prev:   InvalidPageID,
	}
}

// NewInternalNode creates a new empty internal node.
func NewInternalNode(pageID PageID) *Node {
	return &Node{
		pageID:   pageID,
		isLeaf:   false,
		keys:     make([][]byte, 0),
		children: make([]PageID, 0),
	}
}

// search finds where a key belongs in this node.
//
// Returns (index, found):
//   - For leaf nodes:
//     - If found=true: keys[index] equals the search key (exact match)
//     - If found=false: index is where the key WOULD be inserted
//   - For internal nodes:
//     - found is always false (we don't do exact matches in internal nodes)
//     - index is which child pointer to follow: children[index]
//
// This is binary search, O(log n) where n is the number of keys in the node.
func (n *Node) search(key []byte) (index int, found bool) {
	low, high := 0, len(n.keys)

	for low < high {
		mid := (low + high) / 2
		cmp := compareKeys(key, n.keys[mid])

		if cmp == 0 {
			// Exact match
			if n.isLeaf {
				return mid, true
			}
			// For internal nodes, go right on exact match
			// (keys in right subtree are >= separator)
			low = mid + 1
		} else if cmp < 0 {
			// key < keys[mid], search left half
			high = mid
		} else {
			// key > keys[mid], search right half
			low = mid + 1
		}
	}

	return low, false
}

// compareKeys compares two byte slices lexicographically.
// Returns:
//
//	-1 if a < b
//	 0 if a == b
//	+1 if a > b
//
// This is how keys are ordered in the tree. Lexicographic ordering means
// we compare byte-by-byte, like dictionary order for strings.
func compareKeys(a, b []byte) int {
	minLen := len(a)
	if len(b) < minLen {
		minLen = len(b)
	}

	for i := 0; i < minLen; i++ {
		if a[i] < b[i] {
			return -1
		}
		if a[i] > b[i] {
			return 1
		}
	}

	// All compared bytes are equal; shorter slice comes first
	if len(a) < len(b) {
		return -1
	}
	if len(a) > len(b) {
		return 1
	}
	return 0
}

// get retrieves a value from a leaf node.
// Returns (value, true) if found, (nil, false) if not found.
// Only valid for leaf nodes.
func (n *Node) get(key []byte) ([]byte, bool) {
	if !n.isLeaf {
		panic("get called on internal node")
	}

	index, found := n.search(key)
	if !found {
		return nil, false
	}
	return n.values[index], true
}

// insertAt inserts a key-value pair at a specific index in a leaf node.
// This shifts existing entries to make room.
// Does NOT check for duplicates - caller must handle that.
func (n *Node) insertAt(index int, key, value []byte) {
	if !n.isLeaf {
		panic("insertAt called on internal node")
	}

	// Grow the slices by one element
	n.keys = append(n.keys, nil)
	n.values = append(n.values, nil)

	// Shift elements to the right to make room at index
	copy(n.keys[index+1:], n.keys[index:])
	copy(n.values[index+1:], n.values[index:])

	// Insert the new key-value pair
	n.keys[index] = key
	n.values[index] = value
}

// put inserts or updates a key-value pair in a leaf node.
// Returns true if this was an update (key existed), false if it was an insert.
func (n *Node) put(key, value []byte) bool {
	index, found := n.search(key)

	if found {
		// Key exists, update the value
		n.values[index] = value
		return true
	}

	// Key doesn't exist, insert at the correct position
	n.insertAt(index, key, value)
	return false
}

// delete removes a key from a leaf node.
// Returns true if the key was found and deleted, false if not found.
func (n *Node) delete(key []byte) bool {
	if !n.isLeaf {
		panic("delete called on internal node")
	}

	index, found := n.search(key)
	if !found {
		return false
	}

	// Remove by shifting everything left
	n.keys = append(n.keys[:index], n.keys[index+1:]...)
	n.values = append(n.values[:index], n.values[index+1:]...)

	return true
}

// findChild returns the child page ID to follow when searching for a key.
// Only valid for internal nodes.
func (n *Node) findChild(key []byte) PageID {
	if n.isLeaf {
		panic("findChild called on leaf node")
	}

	index, _ := n.search(key)
	return n.children[index]
}

// insertChild inserts a new key and child pointer into an internal node.
// The child goes to the RIGHT of the key.
//
// This is used after a child node splits:
//   - The split produces a new right node and a separator key
//   - We insert that separator key here
//   - The new child pointer goes to the right of the separator
//
// Before: children = [A, B, C], keys = [10, 20]
//
//	Means: A has keys <10, B has keys [10,20), C has keys ≥20
//
// After insertChild(15, D) at index 1:
//
//	children = [A, B, D, C], keys = [10, 15, 20]
//	Means: A<10, B=[10,15), D=[15,20), C≥20
func (n *Node) insertChild(index int, key []byte, child PageID) {
	if n.isLeaf {
		panic("insertChild called on leaf node")
	}

	// Insert the key at index
	n.keys = append(n.keys, nil)
	copy(n.keys[index+1:], n.keys[index:])
	n.keys[index] = key

	// Insert the child at index+1 (to the right of the key)
	n.children = append(n.children, InvalidPageID)
	copy(n.children[index+2:], n.children[index+1:])
	n.children[index+1] = child
}

// numKeys returns the number of keys in this node.
func (n *Node) numKeys() int {
	return len(n.keys)
}

// splitLeaf splits a leaf node into two nodes.
// Returns:
//   - The new right node (caller must assign it a pageID and persist it)
//   - The separator key to insert into the parent
//
// After split:
//   - Original node (n) keeps the left half of keys/values
//   - New node gets the right half
//   - Separator is the first key of the new right node
//
// The caller is responsible for:
//   - Allocating a page ID for the new node
//   - Updating the parent with the separator and new child pointer
//   - Updating next/prev pointers of neighboring leaves
func (n *Node) splitLeaf(newPageID PageID) (*Node, []byte) {
	if !n.isLeaf {
		panic("splitLeaf called on internal node")
	}

	// Find the midpoint - left node keeps [0, mid), right gets [mid, end)
	mid := len(n.keys) / 2

	// Create the new right node
	right := NewLeafNode(newPageID)

	// Move the right half of keys and values to the new node
	right.keys = make([][]byte, len(n.keys)-mid)
	right.values = make([][]byte, len(n.values)-mid)
	copy(right.keys, n.keys[mid:])
	copy(right.values, n.values[mid:])

	// Update the leaf chain pointers
	// Before: ... <-> n <-> oldNext <-> ...
	// After:  ... <-> n <-> right <-> oldNext <-> ...
	right.next = n.next
	right.prev = n.pageID
	n.next = newPageID
	// Note: caller must also update oldNext.prev = newPageID if oldNext exists

	// Truncate the original node to keep only the left half
	n.keys = n.keys[:mid]
	n.values = n.values[:mid]

	// The separator is the first key of the right node
	// We copy it because the right node owns that memory
	separator := make([]byte, len(right.keys[0]))
	copy(separator, right.keys[0])

	return right, separator
}

// splitInternal splits an internal node into two nodes.
// Returns:
//   - The new right node
//   - The separator key to insert into the parent
//
// Unlike leaf splits, the separator key is MOVED up, not copied.
// It won't exist in either the left or right node after the split.
//
// Before (5 keys, 6 children):
//   keys:     [10, 20, 30, 40, 50]
//   children: [A,  B,  C,  D,  E,  F]
//
// After split at mid=2 (key "30" moves up):
//   Left:  keys=[10, 20], children=[A, B, C]
//   Right: keys=[40, 50], children=[D, E, F]
//   Separator: 30
func (n *Node) splitInternal(newPageID PageID) (*Node, []byte) {
	if n.isLeaf {
		panic("splitInternal called on leaf node")
	}

	// Find the midpoint
	// The key at mid becomes the separator (moved up, not kept)
	mid := len(n.keys) / 2

	// Create the new right node
	right := NewInternalNode(newPageID)

	// The separator key is removed from this level entirely
	separator := make([]byte, len(n.keys[mid]))
	copy(separator, n.keys[mid])

	// Right node gets keys AFTER the separator (mid+1 onwards)
	right.keys = make([][]byte, len(n.keys)-mid-1)
	copy(right.keys, n.keys[mid+1:])

	// Right node gets children from mid+1 onwards
	// Remember: len(children) = len(keys) + 1
	// Left keeps children [0, mid+1), right gets [mid+1, end)
	right.children = make([]PageID, len(n.children)-mid-1)
	copy(right.children, n.children[mid+1:])

	// Truncate the original node
	n.keys = n.keys[:mid]
	n.children = n.children[:mid+1]

	return right, separator
}