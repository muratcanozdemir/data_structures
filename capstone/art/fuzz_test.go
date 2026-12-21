package art

import (
	"slices"
	"testing"
)

// FuzzOps runs operations that the fuzzer spells out in bytes against a model,
// with keys of up to three bytes drawn from four, so that keys are often
// prefixes of one another and nodes are often cut and joined.
func FuzzOps(f *testing.F) {
	f.Add([]byte{0, 1, 2, 0, 1, 3, 1, 1, 2, 0, 0, 0})
	f.Add([]byte{0, 3, 3, 3, 0, 3, 3, 0, 3, 0, 1, 3, 3, 3})
	f.Fuzz(func(t *testing.T, ops []byte) {
		tree, want := New[int](), model{}
		for i := 0; i+1 < len(ops); {
			op, n := ops[i]%3, int(ops[i+1]%4)
			if i+2+n > len(ops) {
				break
			}
			key := make([]byte, n)
			for j := range key {
				key[j] = "\x00a\x80\xff"[ops[i+2+j]%4]
			}
			i += 2 + n
			k := string(key)
			switch op {
			case 0:
				tree.Put(k, i)
				want[k] = i
			case 1:
				_, had := want[k]
				if tree.Delete(k) != had {
					t.Fatalf("Delete(%q) disagrees", k)
				}
				delete(want, k)
			default:
				if v, ok := tree.Get(k); ok != (want[k] != 0 || hasKey(want, k)) || ok && v != want[k] {
					t.Fatalf("Get(%q) = %d, %v", k, v, ok)
				}
			}
			if err := tree.check(); err != nil {
				t.Fatal(err)
			}
		}
		if got := scanned(tree, "", ""); !slices.Equal(got, want.sorted()) {
			t.Fatalf("scan %q, want %q", got, want.sorted())
		}
	})
}

func hasKey(m model, k string) bool { _, ok := m[k]; return ok }
