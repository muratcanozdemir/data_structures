package stark

import "math/bits"

// ANCHOR: ntt

// ntt turns the coefficients of a polynomial into its values at 1, w, w^2, ...,
// where w generates the subgroup of that size. This is the fast Fourier
// transform, in a finite field, so it takes n log n steps and is exact.
func ntt(a []Elem, w Elem) {
	n := len(a)
	shift := 64 - bits.TrailingZeros(uint(n))
	for i := range a {
		if j := int(bits.Reverse64(uint64(i)) >> shift); i < j {
			a[i], a[j] = a[j], a[i]
		}
	}
	for length := 2; length <= n; length *= 2 {
		step := w.Exp(uint64(n / length))
		for start := 0; start < n; start += length {
			twiddle := Elem(1)
			for i := start; i < start+length/2; i++ {
				u, v := a[i], a[i+length/2].Mul(twiddle)
				a[i], a[i+length/2] = u.Add(v), u.Sub(v)
				twiddle = twiddle.Mul(step)
			}
		}
	}
}

// interpolate is the reverse: from values on the subgroup to coefficients.
func interpolate(values []Elem) []Elem {
	n := len(values)
	a := append([]Elem(nil), values...)
	ntt(a, rootOfUnity(n).Inv())
	scale := Elem(n).Inv()
	for i := range a {
		a[i] = a[i].Mul(scale)
	}
	return a
}

// extend evaluates a polynomial on the coset offset*subgroup of the given size.
func extend(coefficients []Elem, size int, offset Elem) []Elem {
	a := make([]Elem, size)
	power := Elem(1)
	for i, c := range coefficients {
		a[i] = c.Mul(power)
		power = power.Mul(offset)
	}
	ntt(a, rootOfUnity(size))
	return a
}

// ANCHOR_END: ntt
