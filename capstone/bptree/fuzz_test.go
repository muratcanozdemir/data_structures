package bptree

import (
	"bytes"
	"encoding/binary"
	"encoding/gob"
	"errors"
	"hash/crc32"
	"os"
	"path/filepath"
	"testing"

	"github.com/muratcanozdemir/data_structures/capstone/record"
)

// frame puts a page's length and checksum in front of it.
func frame(content []byte) []byte {
	out := binary.BigEndian.AppendUint32(nil, uint32(len(content)))
	out = binary.BigEndian.AppendUint32(out, crc32.ChecksumIEEE(content))
	return append(out, content...)
}

func encoded(t testing.TB, value any) []byte {
	var out bytes.Buffer
	if err := gob.NewEncoder(&out).Encode(value); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// treeFile is one page followed by the footer that the offset points at.
func treeFile(leaf, foot []byte, offset uint64) []byte {
	return binary.BigEndian.AppendUint64(append(frame(leaf), frame(foot)...), offset)
}

// readTree opens a tree holding file and reads all of it that it can.
func readTree(t testing.TB, path string, file []byte) error {
	if err := os.WriteFile(path, file, 0o600); err != nil {
		t.Fatal(err)
	}
	tree, err := Open(path)
	if err != nil {
		return err
	}
	defer tree.Close()
	visit := func(Pair) {}
	for _, key := range []string{"", "a", "k000001", "zzz"} {
		if _, _, getErr := tree.Get(key); getErr != nil {
			err = getErr
		}
	}
	return errors.Join(err, tree.Scan("", "~", visit), tree.All(visit))
}

// Each of these has correct checksums, as a faulty writer's file would.
func TestMalformedTrees(t *testing.T) {
	leaf := encoded(t, page{Keys: []string{"a"}, Values: [][]byte{[]byte("x")}})
	at := span{0, len(frame(leaf))}
	filter := bytes.Repeat([]byte{0xff}, 8)
	root := func(p page) []byte {
		content := encoded(t, p)
		return treeFile(content, encoded(t, footer{Root: span{0, len(frame(content))}, Bloom: filter}), uint64(len(frame(content))))
	}
	for name, file := range map[string][]byte{
		"negative offset": treeFile(leaf, encoded(t, footer{Root: at, Bloom: filter}), 1<<63),
		"no filter":       treeFile(leaf, encoded(t, footer{Root: at}), uint64(at.Length)),
		"page longer than the file": treeFile(leaf, encoded(t, footer{Root: span{0, 1 << 62}, Leaves: []span{{0, 1 << 62}}, Bloom: filter}),
			uint64(at.Length)),
		"leaf short of values":   root(page{Keys: []string{"a", "b"}, Values: [][]byte{[]byte("x")}}),
		"node short of children": root(page{Keys: []string{"", "a"}, Children: []span{{0, 16}}}),
		"node with no keys":      root(page{Children: []span{{0, 16}}}),
		"node listed as a leaf": func() []byte {
			node := encoded(t, page{Keys: []string{"a"}, Children: []span{at}})
			nodeAt := span{at.Length, len(frame(node))}
			foot := encoded(t, footer{Root: at, Leaves: []span{nodeAt}, Bloom: filter})
			return binary.BigEndian.AppendUint64(append(append(frame(leaf), frame(node)...), frame(foot)...), uint64(at.Length+nodeAt.Length))
		}(),
	} {
		t.Run(name, func(t *testing.T) {
			if err := readTree(t, filepath.Join(t.TempDir(), "tree"), file); !errors.Is(err, record.ErrCorrupt) {
				t.Errorf("got %v, want corrupt", err)
			}
		})
	}
}

// A node that is its own child must not be followed for ever.
func TestNodeBelowItself(t *testing.T) {
	node := page{Keys: []string{""}, Children: []span{{0, 0}}}
	// The length of the node depends on the length written inside it.
	for length := 0; node.Children[0].Length != len(frame(encoded(t, node))); length++ {
		node.Children[0].Length = length
	}
	at := node.Children[0]
	foot := encoded(t, footer{Root: at, Bloom: bytes.Repeat([]byte{0xff}, 8)})
	err := readTree(t, filepath.Join(t.TempDir(), "tree"), treeFile(encoded(t, node), foot, uint64(at.Length)))
	if !errors.Is(err, record.ErrCorrupt) {
		t.Errorf("got %v, want corrupt", err)
	}
}

// FuzzPages checks that no tree with correct checksums crashes its reader.
func FuzzPages(f *testing.F) {
	leaf := encoded(f, page{Keys: []string{"a", "k000001"}, Values: [][]byte{[]byte("x"), []byte("y")}})
	at := span{0, len(frame(leaf))}
	foot := encoded(f, footer{Root: at, Leaves: []span{at}, Bloom: bytes.Repeat([]byte{0xff}, 8)})
	f.Add(leaf, foot, uint64(at.Length))
	path := filepath.Join(f.TempDir(), "tree")
	f.Fuzz(func(t *testing.T, leaf, foot []byte, offset uint64) { readTree(t, path, treeFile(leaf, foot, offset)) })
}
