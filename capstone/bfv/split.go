package bfv

import "fmt"

// Size is the bytes a ciphertext takes to send.
func (s *Scheme) Size(ct Ciphertext) int { return len(ct.c) * ((s.N*s.LogQ + 7) / 8) }

// digits is how many plaintext-sized digits a coefficient modulo q has.
func (s *Scheme) digits(size int) int { return (s.LogQ + size - 1) / size }

// ANCHOR: split

// Split writes a ciphertext as plaintexts: each coefficient in digits of the
// plaintext modulus, which must be a power of two. So a ciphertext can itself
// be encrypted, or multiplied by a ciphertext as if it were public.
func (s *Scheme) Split(ct Ciphertext) ([]Plaintext, error) {
	size, err := s.digitSize()
	if err != nil {
		return nil, err
	}
	var out []Plaintext
	for _, c := range ct.c {
		for d := range s.digits(size) {
			pt := make(Plaintext, s.N)
			for i, v := range c {
				pt[i] = v >> (d * size) & (s.T - 1)
			}
			out = append(out, pt)
		}
	}
	return out, nil
}

// Join makes the ciphertext that Split took apart.
func (s *Scheme) Join(parts []Plaintext) (Ciphertext, error) {
	size, err := s.digitSize()
	if err != nil {
		return Ciphertext{}, err
	}
	per := s.digits(size)
	if len(parts) == 0 || len(parts)%per != 0 {
		return Ciphertext{}, fmt.Errorf("bfv: %d digits, not a multiple of %d", len(parts), per)
	}
	var ct Ciphertext
	for p := 0; p < len(parts); p += per {
		c := make(poly, s.N)
		for d, pt := range parts[p : p+per] {
			if len(pt) != s.N {
				return Ciphertext{}, fmt.Errorf("bfv: a digit of %d coefficients", len(pt))
			}
			for i, v := range pt {
				c[i] |= v << (d * size) & s.ring.mask()
			}
		}
		ct.c = append(ct.c, c)
	}
	return ct, nil
}

// ANCHOR_END: split

func (s *Scheme) digitSize() (int, error) {
	if s.T&(s.T-1) != 0 {
		return 0, fmt.Errorf("bfv: %d is not a power of two", s.T)
	}
	size := 0
	for t := s.T; t > 1; t >>= 1 {
		size++
	}
	return size, nil
}
