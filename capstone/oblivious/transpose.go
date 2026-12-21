package oblivious

// The matrices are stored a row after another, a rows×cols matrix in a, and
// its transpose in b, which is cols×rows. For the cache, a is at address 0 and
// b follows it.

// TransposeNaive copies a into b a row at a time, so that it writes b down a column.
func TransposeNaive(a, b []uint64, rows, cols int, c *Cache) {
	for i := 0; i < rows; i++ {
		for j := 0; j < cols; j++ {
			move(a, b, rows, cols, i, j, c)
		}
	}
}

// Transpose copies a into b by splitting the larger side of the part left to do
// in half, and doing each half, until it is one element. Wherever the
// cache's size and block lie, there is a split of the part that fits in it, and
// then every block that the part takes is read once.
func Transpose(a, b []uint64, rows, cols int, c *Cache) {
	transpose(a, b, rows, cols, 0, rows, 0, cols, c)
}

func transpose(a, b []uint64, rows, cols, i0, i1, j0, j1 int, c *Cache) {
	switch {
	case i1-i0 >= j1-j0 && i1-i0 > 1:
		mid := (i0 + i1) / 2
		transpose(a, b, rows, cols, i0, mid, j0, j1, c)
		transpose(a, b, rows, cols, mid, i1, j0, j1, c)
	case j1-j0 > 1:
		mid := (j0 + j1) / 2
		transpose(a, b, rows, cols, i0, i1, j0, mid, c)
		transpose(a, b, rows, cols, i0, i1, mid, j1, c)
	case i1 > i0:
		move(a, b, rows, cols, i0, j0, c)
	}
}

func move(a, b []uint64, rows, cols, i, j int, c *Cache) {
	c.Touch(i*cols + j)
	c.Touch(rows*cols + j*rows + i)
	b[j*rows+i] = a[i*cols+j]
}
