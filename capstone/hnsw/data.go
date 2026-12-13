package hnsw

import "math/rand/v2"

// Uniform returns n random vectors pointing in all directions alike. Nothing
// is near anything else in particular, the hardest case for an index.
func Uniform(r *rand.Rand, n, dim int) [][]float32 {
	out := make([][]float32, n)
	for i := range out {
		out[i] = make([]float32, dim)
		for j := range out[i] {
			out[i][j] = float32(r.NormFloat64())
		}
	}
	return out
}

// Clustered returns n vectors scattered around a hundred random centres, as
// documents gather around topics.
func Clustered(r *rand.Rand, n, dim int) [][]float32 {
	centres := Uniform(r, 100, dim)
	out := Uniform(r, n, dim)
	for _, v := range out {
		centre := centres[r.IntN(len(centres))]
		for j := range v {
			v[j] = centre[j] + 0.5*v[j]
		}
	}
	return out
}
