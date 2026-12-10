package stark

// ANCHOR: fold

// fold is one step of FRI. A polynomial splits into even and odd powers,
// f(x) = e(x^2) + x*o(x^2), and e + beta*o has half the degree. Its value at
// x^2 comes from f(x) and f(-x) alone.
func fold(atX, atMinusX Ext, inverseX Elem, beta Ext) Ext {
	half := Elem((P + 1) / 2) // 1/2
	even := atX.Add(atMinusX).Scale(half)
	odd := atX.Sub(atMinusX).Scale(half.Mul(inverseX))
	return even.Add(beta.Mul(odd))
}

// foldAll folds the values on the coset offset*subgroup into values on the
// coset of the squares, half as many. In the first half of the domain are the
// points x, and in the second, at the same places, the points -x.
func foldAll(values []Ext, offset Elem, beta Ext) []Ext {
	half := len(values) / 2
	out := make([]Ext, half)
	inverseX, step := offset.Inv(), rootOfUnity(len(values)).Inv()
	for i := range out {
		out[i] = fold(values[i], values[i+half], inverseX, beta)
		inverseX = inverseX.Mul(step)
	}
	return out
}

// ANCHOR_END: fold
