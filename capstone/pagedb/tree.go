package pagedb

import (
	"slices"
	"sort"
)

// The B+ tree. A node is split before a key is added below it if it is full,
// and filled before a key is removed below it if it is at its minimum. So one
// pass down is enough, and each such change is one log record that a crash
// keeps whole or loses whole.

// child returns the index of the child that covers key: keys equal to a
// separator are to its right.
func child(keys []string, key string) int {
	return sort.Search(len(keys), func(i int) bool { return keys[i] > key })
}

// change is a structure change in progress: the pages it has pinned.
type change struct {
	db     *DB
	frames []*frame
}

func (c *change) get(id uint32) (*frame, error) {
	f, err := c.db.pool.get(id)
	if err == nil {
		c.frames = append(c.frames, f)
	}
	return f, err
}

func (c *change) release() {
	for _, f := range c.frames {
		f.release()
	}
	c.frames = nil
}

// commit logs the new content of the pages and lets them go.
func (c *change) commit(changed ...*frame) error {
	r := &logRecord{Type: recStructure}
	for _, f := range changed {
		r.Pages = append(r.Pages, pageImage{f.id, *f.page})
	}
	at, err := c.db.log.append(r)
	if err != nil {
		return err
	}
	for _, f := range changed {
		f.changed(at)
	}
	c.release()
	return nil
}

// allocate returns an unused page, from the free list if it has one.
func (c *change) allocate(meta *frame) (*frame, error) {
	id := meta.page.Free
	if id == 0 {
		id = meta.page.Count
		meta.page.Count++
		return c.get(id)
	}
	f, err := c.get(id)
	if err == nil {
		meta.page.Free = f.page.Next
		*f.page = page{LSN: f.page.LSN}
	}
	return f, err
}

func free(meta, f *frame) {
	*f.page = page{LSN: f.page.LSN, Kind: pageFree, Next: meta.page.Free}
	meta.page.Free = f.id
}

// leaf returns the leaf that covers key, pinned.
func (db *DB) leaf(key string) (*frame, error) {
	meta, err := db.pool.get(0)
	if err != nil {
		return nil, err
	}
	id := meta.page.Root
	meta.release()
	for {
		f, err := db.pool.get(id)
		if err != nil || f.page.Kind == pageLeaf {
			return f, err
		}
		id = f.page.Children[child(f.page.Keys, key)]
		f.release()
	}
}

// makeRoom returns the leaf that covers key, pinned, with room for one more.
func (db *DB) makeRoom(key string) (*frame, error) {
	c := &change{db: db}
	defer c.release()
	meta, err := c.get(0)
	if err != nil {
		return nil, err
	}
	order := meta.page.Order
	node, err := c.get(meta.page.Root)
	if err != nil {
		return nil, err
	}
	if len(node.page.Keys) == order { // the tree grows by a level
		root, err := c.allocate(meta)
		if err != nil {
			return nil, err
		}
		root.page.Kind, root.page.Children = pageInternal, []uint32{node.id}
		right, err := c.allocate(meta)
		if err != nil {
			return nil, err
		}
		split(root.page, 0, node.page, right)
		meta.page.Root = root.id
		if err := c.commit(meta, root, node, right); err != nil {
			return nil, err
		}
		return db.makeRoom(key)
	}
	id := node.id
	c.release()
	for {
		node, err := c.get(id)
		if err != nil {
			return nil, err
		}
		if node.page.Kind == pageLeaf {
			c.frames = nil // the caller releases it
			return node, nil
		}
		next, err := c.get(node.page.Children[child(node.page.Keys, key)])
		if err != nil {
			return nil, err
		}
		if len(next.page.Keys) == order {
			meta, err := c.get(0)
			if err != nil {
				return nil, err
			}
			right, err := c.allocate(meta)
			if err != nil {
				return nil, err
			}
			split(node.page, child(node.page.Keys, key), next.page, right)
			if err := c.commit(meta, node, next, right); err != nil {
				return nil, err
			}
			continue // look again: key may now belong to the right half
		}
		id = next.id
		c.release()
	}
}

// split moves the upper half of left, child i of parent, into right.
func split(parent *page, i int, left *page, right *frame) {
	middle := len(left.Keys) / 2
	separator := left.Keys[middle]
	right.page.Kind = left.Kind
	if left.Kind == pageLeaf {
		right.page.Keys = slices.Clone(left.Keys[middle:])
		right.page.Values = slices.Clone(left.Values[middle:])
		left.Values = left.Values[:middle]
	} else { // the middle key moves up
		right.page.Keys = slices.Clone(left.Keys[middle+1:])
		right.page.Children = slices.Clone(left.Children[middle+1:])
		left.Children = left.Children[:middle+1]
	}
	left.Keys = left.Keys[:middle]
	parent.Keys = slices.Insert(parent.Keys, i, separator)
	parent.Children = slices.Insert(parent.Children, i+1, right.id)
}

// makeSpare returns the leaf that covers key, pinned, holding more than its
// minimum unless it is the root.
func (db *DB) makeSpare(key string) (*frame, error) {
	c := &change{db: db}
	defer c.release()
	meta, err := c.get(0)
	if err != nil {
		return nil, err
	}
	id, minimum := meta.page.Root, (meta.page.Order-1)/2
	c.release()
	for {
		node, err := c.get(id)
		if err != nil {
			return nil, err
		}
		if node.page.Kind == pageLeaf {
			c.frames = nil // the caller releases it
			return node, nil
		}
		i := child(node.page.Keys, key)
		next, err := c.get(node.page.Children[i])
		if err != nil {
			return nil, err
		}
		if len(next.page.Keys) > minimum {
			id = next.id
			c.release()
			continue
		}
		// Borrow from a neighbour, or merge with it.
		j := i - 1 // the separator between the two
		if i == 0 {
			j = 0
		}
		left, right := next, next
		if i == 0 {
			right, err = c.get(node.page.Children[1])
		} else {
			left, err = c.get(node.page.Children[j])
		}
		if err != nil {
			return nil, err
		}
		meta, err := c.get(0)
		if err != nil {
			return nil, err
		}
		switch {
		case i == 0 && len(right.page.Keys) > minimum:
			rotateLeft(node.page, j, left.page, right.page)
			err = c.commit(node, left, right)
		case i > 0 && len(left.page.Keys) > minimum:
			rotateRight(node.page, j, left.page, right.page)
			err = c.commit(node, left, right)
		default:
			merge(node.page, j, left.page, right.page)
			free(meta, right)
			if node.id == meta.page.Root && len(node.page.Keys) == 0 {
				meta.page.Root, id = left.id, left.id // the tree loses a level
				free(meta, node)
			}
			err = c.commit(meta, node, left, right)
		}
		if err != nil {
			return nil, err
		}
	}
}

// rotateLeft moves the first entry of right to the end of left. Separator j of
// parent lies between them.
func rotateLeft(parent *page, j int, left, right *page) {
	if left.Kind == pageLeaf {
		left.Keys, left.Values = append(left.Keys, right.Keys[0]), append(left.Values, right.Values[0])
		right.Keys, right.Values = right.Keys[1:], right.Values[1:]
		parent.Keys[j] = right.Keys[0]
		return
	}
	left.Keys = append(left.Keys, parent.Keys[j])
	left.Children = append(left.Children, right.Children[0])
	parent.Keys[j] = right.Keys[0]
	right.Keys, right.Children = right.Keys[1:], right.Children[1:]
}

// rotateRight moves the last entry of left to the front of right.
func rotateRight(parent *page, j int, left, right *page) {
	last := len(left.Keys) - 1
	if left.Kind == pageLeaf {
		right.Keys = slices.Insert(right.Keys, 0, left.Keys[last])
		right.Values = slices.Insert(right.Values, 0, left.Values[last])
		left.Keys, left.Values = left.Keys[:last], left.Values[:last]
		parent.Keys[j] = right.Keys[0]
		return
	}
	right.Keys = slices.Insert(right.Keys, 0, parent.Keys[j])
	right.Children = slices.Insert(right.Children, 0, left.Children[last+1])
	parent.Keys[j] = left.Keys[last]
	left.Keys, left.Children = left.Keys[:last], left.Children[:last+1]
}

// merge moves everything in right into left and drops their separator.
func merge(parent *page, j int, left, right *page) {
	if left.Kind == pageInternal {
		left.Keys = append(left.Keys, parent.Keys[j])
		left.Children = append(left.Children, right.Children...)
	}
	left.Keys = append(left.Keys, right.Keys...)
	left.Values = append(left.Values, right.Values...)
	parent.Keys = slices.Delete(parent.Keys, j, j+1)
	parent.Children = slices.Delete(parent.Children, j+1, j+2)
}

// lookup returns the value of key in a leaf.
func (p *page) lookup(key string) ([]byte, bool) {
	if i, found := slices.BinarySearch(p.Keys, key); found {
		return p.Values[i], true
	}
	return nil, false
}

// set gives key a value in a leaf, or removes it.
func (p *page) set(key string, value []byte, present bool) {
	i, found := slices.BinarySearch(p.Keys, key)
	switch {
	case present && found:
		p.Values[i] = slices.Clone(value)
	case present:
		p.Keys = slices.Insert(p.Keys, i, key)
		p.Values = slices.Insert(p.Values, i, append([]byte{}, value...))
	case found:
		p.Keys = slices.Delete(p.Keys, i, i+1)
		p.Values = slices.Delete(p.Values, i, i+1)
	}
}

// walk calls visit for each pair under page id with from <= key < to, in order.
func (db *DB) walk(id uint32, from, to string, visit func(string, []byte)) error {
	f, err := db.pool.get(id)
	if err != nil {
		return err
	}
	// Copy, so that nothing stays pinned while descending.
	p := *f.page
	keys, values, children := slices.Clone(p.Keys), slices.Clone(p.Values), slices.Clone(p.Children)
	f.release()
	if p.Kind == pageLeaf {
		for i, key := range keys {
			if key >= from && key < to {
				visit(key, slices.Clone(values[i]))
			}
		}
		return nil
	}
	for i := child(keys, from); i < len(children) && (i == 0 || keys[i-1] < to); i++ {
		if err := db.walk(children[i], from, to, visit); err != nil {
			return err
		}
	}
	return nil
}
