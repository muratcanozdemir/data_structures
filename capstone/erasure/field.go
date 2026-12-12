package erasure

// ANCHOR: field

// Bytes form a field of 256 elements: addition is exclusive or, and
// multiplication is that of polynomials over bits, reduced by
// x^8 + x^4 + x^3 + x^2 + 1. Every element but zero is a power of x, so
// multiplying is adding logarithms.
var exps, logs = func() (e [510]byte, l [256]int) {
	x := 1
	for i := range 255 {
		e[i], e[i+255], l[x] = byte(x), byte(x), i
		if x <<= 1; x >= 256 {
			x ^= 0x11d
		}
	}
	return e, l
}()

func mul(a, b byte) byte {
	if a == 0 || b == 0 {
		return 0
	}
	return exps[logs[a]+logs[b]]
}

// inverse of a, which must not be zero.
func inverse(a byte) byte { return exps[255-logs[a]] }

// ANCHOR_END: field

// addMul adds c times in to out.
func addMul(out, in []byte, c byte) {
	var table [256]byte
	for i := range table {
		table[i] = mul(byte(i), c)
	}
	for i, v := range in {
		out[i] ^= table[v]
	}
}
