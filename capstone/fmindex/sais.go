package fmindex

// SuffixArray returns the starting positions of the suffixes of text in sorted
// order, in time linear in len(text), by induced sorting (Nong, Zhang and Chan,
// 2009; "SA-IS"). Their idea: the suffixes that start at a local minimum of the
// text (call them the corners) decide the order of all the others, so sort the
// corners, by recursion on a shorter text made of their names, and then deduce
// the order of everything else in two sweeps.
func SuffixArray(text []byte) []int32 {
	s := make([]int32, len(text)+1) // the sentinel 0 sorts before every byte
	for i, c := range text {
		s[i] = int32(c) + 1
	}
	return sais(s, 257)[1:] // the sentinel's own suffix is first
}

// sais sorts the suffixes of s, which must end in a 0 that occurs nowhere else.
// Every value is below k.
func sais(s []int32, k int) []int32 {
	n := len(s)
	sa := make([]int32, n)
	if n == 1 {
		return sa
	}
	// Types: a suffix is S-type if it is smaller than the one after it, else L.
	isS := make([]bool, n)
	isS[n-1] = true
	for i := n - 2; i >= 0; i-- {
		isS[i] = s[i] < s[i+1] || (s[i] == s[i+1] && isS[i+1])
	}
	corner := func(i int) bool { return i > 0 && isS[i] && !isS[i-1] }

	counts := make([]int32, k)
	for _, c := range s {
		counts[c]++
	}
	bkt := make([]int32, k)
	buckets := func(end bool) {
		var sum int32
		for c := range k {
			sum += counts[c]
			if end {
				bkt[c] = sum
			} else {
				bkt[c] = sum - counts[c]
			}
		}
	}
	// ANCHOR: induce
	// Given the corners in place, find every other suffix: the L-types left to
	// right (each is the predecessor of something already placed), then the
	// S-types right to left.
	induce := func() {
		buckets(false)
		for i := 0; i < n; i++ {
			if p := sa[i]; p > 0 && !isS[p-1] {
				sa[bkt[s[p-1]]] = p - 1
				bkt[s[p-1]]++
			}
		}
		buckets(true)
		for i := n - 1; i >= 0; i-- {
			if p := sa[i]; p > 0 && isS[p-1] {
				bkt[s[p-1]]--
				sa[bkt[s[p-1]]] = p - 1
			}
		}
	}
	// ANCHOR_END: induce
	clear := func() {
		for i := range sa {
			sa[i] = -1
		}
	}

	// First pass: corners dropped in text order at the ends of their buckets.
	// This sorts the substrings from one corner to the next.
	clear()
	buckets(true)
	var corners []int32
	for i := 1; i < n; i++ {
		if corner(i) {
			corners = append(corners, int32(i))
			bkt[s[i]]--
			sa[bkt[s[i]]] = int32(i)
		}
	}
	induce()

	// Name the substrings: equal ones share a name.
	m := 0
	for _, p := range sa {
		if corner(int(p)) {
			sa[m] = p
			m++
		}
	}
	for i := m; i < n; i++ {
		sa[i] = -1
	}
	name, prev := 0, -1
	for i := 0; i < m; i++ {
		pos := int(sa[i])
		differ := prev < 0
		for d := 0; !differ; d++ {
			if s[pos+d] != s[prev+d] || isS[pos+d] != isS[prev+d] {
				differ = true
			} else if d > 0 && (corner(pos+d) || corner(prev+d)) {
				break
			}
		}
		if differ {
			name++
			prev = pos
		}
		sa[m+pos/2] = int32(name - 1) // corners are two apart at least
	}
	s1 := make([]int32, 0, m)
	for _, v := range sa[m:] {
		if v >= 0 {
			s1 = append(s1, v)
		}
	}

	// The order of the corners: by the names if all differ, else by recursion.
	var order []int32
	if name < m {
		order = sais(s1, name)
	} else {
		order = make([]int32, m)
		for i, v := range s1 {
			order[v] = int32(i)
		}
	}

	// Second pass: the corners in their true order, then induce again.
	clear()
	buckets(true)
	for i := m - 1; i >= 0; i-- {
		p := corners[order[i]]
		bkt[s[p]]--
		sa[bkt[s[p]]] = p
	}
	induce()
	return sa
}
