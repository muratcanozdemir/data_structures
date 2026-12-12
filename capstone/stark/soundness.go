package stark

import "math"

// ANCHOR: soundness

// Soundness is how many bits stand between a forger and a false claim of this
// size: passing it takes about 2 to that many hashes. It adds up the ways to
// get lucky, in the unique decoding regime, where nothing is conjectured. The
// theorems are those of Ben-Sasson, Carmon, Ishai, Kopparty and Saraf,
// "Proximity Gaps for Reed-Solomon Codes" (ECCC TR20-083).
func Soundness(air AIR, length int) (float64, error) {
	s, err := sizesFor(air, length)
	if err != nil {
		return 0, err
	}
	field := math.Pow(P, 2)
	rate := float64(s.composition) / float64(s.domain)
	distance := (1 - rate) / 2 // how far from low degree a word may be and still be decoded

	// Random weights make false claims add up to something close to a low
	// degree polynomial (Theorem 1.7, with Remark 1.5).
	weights := float64(s.domain) / field
	// A random challenge folds something far from low degree into something
	// close to it (Theorem 1.4), summed over the rounds.
	folding := float64(s.domain) / field
	// Every query misses the places where the forger's layers disagree. The
	// proof of work multiplies the cost of each try at this.
	querying := math.Pow(1-distance, queries) * math.Pow(2, -grindingBits)
	// Two openings of one commitment would take a collision of SHA-256.
	hashing := math.Pow(2, -128)

	// The challenges of a second round could make unequal products of one
	// factor for each row come out equal.
	products := 0.0
	if air.Extra != nil {
		products = float64(length) / field
	}

	return -math.Log2(weights + folding + querying + hashing + products), nil
}

// ANCHOR_END: soundness
