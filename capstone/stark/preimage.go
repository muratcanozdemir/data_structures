package stark

// ANCHOR: preimage

// Preimage is the claim "I know a number that, after length-1 steps of
// x -> x^7 + 42, gives result". Only the last row is public, so a proof says
// nothing about where the chain started. (Seventh powers, because cubing and
// fifth powers do not give every number exactly once in this field. The chain
// is a toy, not a secure hash.)
func Preimage(length int, result Elem) AIR {
	return AIR{
		Name: "x^7+42", Width: 1, Degree: 7,
		Transition: func(row, next, _ []Elem) []Elem {
			return []Elem{next[0].Sub(step(row[0]))}
		},
		Boundary: []Boundary{{Row: length - 1, Column: 0, Value: result}},
	}
}

func step(x Elem) Elem { return x.Exp(7).Add(42) }

// PreimageTrace runs the chain from secret.
func PreimageTrace(secret Elem, length int) (trace [][]Elem, result Elem) {
	x := secret
	for range length {
		trace = append(trace, []Elem{x})
		result, x = x, step(x)
	}
	return trace, result
}

// ANCHOR_END: preimage
