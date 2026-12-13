package minilm

import "math"

// dot is unrolled and slices its way along, which spares the bounds checks: it
// is where nearly all the time goes.
func dot(a, b []float32) float32 {
	b = b[:len(a)]
	var s0, s1, s2, s3 float32
	for len(a) >= 8 && len(b) >= 8 {
		x, y := (*[8]float32)(a), (*[8]float32)(b)
		s0 += x[0]*y[0] + x[4]*y[4]
		s1 += x[1]*y[1] + x[5]*y[5]
		s2 += x[2]*y[2] + x[6]*y[6]
		s3 += x[3]*y[3] + x[7]*y[7]
		a, b = a[8:], b[8:]
	}
	for i, x := range a {
		s0 += x * b[i]
	}
	return s0 + s1 + s2 + s3
}

// apply does l to each row of x.
func (l linear) apply(x []float32, in int) []float32 {
	rows, out := len(x)/in, len(l.bias)
	y := make([]float32, rows*out)
	for r := range rows {
		from := x[r*in : (r+1)*in]
		for j := range out {
			y[r*out+j] = dot(from, l.weight[j*in:(j+1)*in]) + l.bias[j]
		}
	}
	return y
}

// apply gives each row mean 0 and variance 1, then scales and shifts it.
func (n norm) apply(x []float32) {
	for ; len(x) > 0; x = x[Dims:] {
		row := x[:Dims]
		var mean, variance float32
		for _, v := range row {
			mean += v
		}
		mean /= Dims
		for _, v := range row {
			variance += (v - mean) * (v - mean)
		}
		scale := float32(1 / math.Sqrt(float64(variance/Dims)+normEpsilon))
		for i, v := range row {
			row[i] = (v-mean)*scale*n.scale[i] + n.shift[i]
		}
	}
}

// ANCHOR: attention
// attend lets every token look at every other. Each of twelve heads compares a
// token's query with all the keys, turns the scores into shares that add up to
// one, and takes that mix of the values.
func attend(query, key, value []float32) []float32 {
	n := len(query) / Dims
	out := make([]float32, len(query))
	share := make([]float32, n)
	for head := 0; head < Dims; head += headSize {
		for i := range n {
			q := query[i*Dims+head:][:headSize]
			most := float32(math.Inf(-1))
			for j := range share {
				share[j] = dot(q, key[j*Dims+head:][:headSize]) / float32(math.Sqrt(headSize))
				most = max(most, share[j])
			}
			var sum float32
			for j, s := range share {
				share[j] = float32(math.Exp(float64(s - most)))
				sum += share[j]
			}
			mix := out[i*Dims+head:][:headSize]
			for j, s := range share {
				for k, v := range value[j*Dims+head:][:headSize] {
					mix[k] += s / sum * v
				}
			}
		}
	}
	return out
}

// ANCHOR_END: attention

func add(to, from []float32) {
	for i, v := range from[:len(to)] {
		to[i] += v
	}
}

// ANCHOR: encode
// encode runs the tokens through the model and returns the average of what
// comes out for each, scaled to length 1.
func (m *Model) encode(ids []int) []float32 {
	all := append(append([]int{m.vocabulary[start]}, ids...), m.vocabulary[end])
	x := make([]float32, len(all)*Dims)
	for i, id := range all {
		row := x[i*Dims : (i+1)*Dims]
		copy(row, m.word[id*Dims:])
		add(row, m.position[i*Dims:])
		add(row, m.segment)
	}
	m.embedded.apply(x)

	for _, l := range m.layers {
		mixed := l.joined.apply(attend(l.query.apply(x, Dims), l.key.apply(x, Dims), l.value.apply(x, Dims)), Dims)
		add(x, mixed)
		l.attended.apply(x)

		wide := l.widen.apply(x, Dims)
		for i, v := range wide { // GELU
			wide[i] = float32(0.5 * float64(v) * (1 + math.Erf(float64(v)/math.Sqrt2)))
		}
		add(x, l.narrow.apply(wide, hidden))
		l.done.apply(x)
	}

	out := make([]float32, Dims)
	for i := 0; i < len(x); i += Dims {
		add(out, x[i:i+Dims])
	}
	// Dividing by the number of tokens would not change the direction.
	scale := float32(1 / math.Sqrt(float64(dot(out, out))))
	for i := range out {
		out[i] *= scale
	}
	return out
}

// ANCHOR_END: encode
