package mpc

import (
	"errors"
	"fmt"
	"slices"
	"sync"
)

// Share is one party's share of a secret: its point of the polynomial.
type Share = Elem

// maxParties bounds a run.
const maxParties = 64

// Config says who takes part.
type Config struct {
	Parties   int
	Threshold int // how many may pool what they saw and learn nothing
	// Liars are parties that send a wrong share whenever a result is opened.
	Liars []int
}

// Stats says what a computation cost.
type Stats struct {
	Rounds int // of messages: what the time a computation takes depends on
	Sent   int // field elements, by all parties together
}

var errGone = errors.New("mpc: a party has stopped")

type network struct {
	links [][]chan []Elem // by sender and receiver
	gone  []chan struct{} // closed when a party returns
}

// Party is one participant, as its program sees it. All parties run the same
// program, and every call that sends messages must be made by all of them.
type Party struct {
	ID     int // from 1
	n, t   int
	lies   bool
	net    *network
	stats  Stats
	err    error
	weight []Elem // lagrange, for points 1 to n
}

// exchange is a round: it sends out[i] to party i+1 and returns what each party
// sent here.
func (p *Party) exchange(out [][]Elem, count int) [][]Elem {
	p.stats.Rounds++
	me := p.ID - 1
	for to := range p.n {
		if to != me {
			p.stats.Sent += len(out[to])
		}
		select {
		case p.net.links[me][to] <- out[to]:
		case <-p.net.gone[to]:
		}
	}
	in := make([][]Elem, p.n)
	for from := range p.n {
		select {
		case in[from] = <-p.net.links[from][me]:
		case <-p.net.gone[from]:
			// It may have sent before it left.
			select {
			case in[from] = <-p.net.links[from][me]:
			default:
			}
		}
		if len(in[from]) != count && count > 0 {
			p.err = errors.Join(p.err, errGone)
			in[from] = make([]Elem, count)
		}
	}
	return in
}

// ANCHOR: input

// Input shares the values that one party knows. The others give nil; all say how
// many there are.
func (p *Party) Input(owner, count int, values []Elem) []Share {
	out := make([][]Elem, p.n)
	if p.ID == owner {
		if len(values) != count {
			p.err = errors.Join(p.err, fmt.Errorf("mpc: party %d has %d values, not %d", owner, len(values), count))
			values = make([]Elem, count)
		}
		for _, v := range values {
			shares, _ := Split(v, p.t, p.n) // n > t is checked
			for i, s := range shares {
				out[i] = append(out[i], s.Y)
			}
		}
	}
	// Only the owner sends anything.
	in := p.exchange(out, 0)
	if owner < 1 || owner > p.n || len(in[owner-1]) != count {
		p.err = errors.Join(p.err, fmt.Errorf("mpc: no %d values from party %d", count, owner))
		return make([]Share, count)
	}
	return in[owner-1]
}

// ANCHOR_END: input

// Adding shares adds the secrets, since adding polynomials adds their constants.
// These send nothing.

// Add is a+b.
func Add(a, b Share) Share { return a.Add(b) }

// Sub is a-b.
func Sub(a, b Share) Share { return a.Sub(b) }

// Scale is a times a number all know.
func Scale(a Share, k Elem) Share { return a.Mul(k) }

// AddConst is a plus a number all know.
func AddConst(a Share, k Elem) Share { return a.Add(k) }

// ANCHOR: multiply

// Mul multiplies pairs of secrets, all in one round. The product of two shares
// is a point of the product of their polynomials, whose constant is the product
// of the secrets, but whose degree is 2t. To bring it back to t, each party
// shares its point anew, and all take the combination of what they get that
// would have recovered the constant (Gennaro, Rabin and Rabin, 1998). It needs
// 2t+1 points, which is why the parties must be that many.
func (p *Party) Mul(a, b []Share) []Share {
	if len(a) != len(b) {
		p.err = errors.Join(p.err, errors.New("mpc: factors of unequal number"))
		return make([]Share, len(a))
	}
	out := make([][]Elem, p.n)
	for k := range a {
		shares, _ := Split(a[k].Mul(b[k]), p.t, p.n)
		for i, s := range shares {
			out[i] = append(out[i], s.Y)
		}
	}
	in := p.exchange(out, len(a))
	product := make([]Share, len(a))
	for from, values := range in {
		for k, v := range values {
			product[k] = product[k].Add(p.weight[from].Mul(v))
		}
	}
	return product
}

// ANCHOR_END: multiply

// ANCHOR: open

// Open reveals secrets to all: each party sends its share to every other, and
// each puts right what wrong shares it can.
func (p *Party) Open(a []Share) []Elem {
	send := slices.Clone(a)
	if p.lies {
		for i := range send {
			send[i] = send[i].Add(Random())
		}
	}
	out := make([][]Elem, p.n)
	for i := range out {
		out[i] = send
	}
	in := p.exchange(out, len(a))
	opened := make([]Elem, len(a))
	for k := range a {
		points := make([]Point, p.n)
		for i := range points {
			points[i] = Point{i + 1, in[i][k]}
		}
		secret, wrong, err := Correct(points, p.t)
		if err != nil {
			p.err = errors.Join(p.err, err)
		}
		if p.ID == 1 {
			corrected.Add(float64(len(wrong)))
		}
		opened[k] = secret
	}
	return opened
}

// ANCHOR_END: open

// ANCHOR: compare

// Randoms are secrets that no t parties know: sums of what every party chose.
func (p *Party) Randoms(count int) []Share {
	out := make([][]Elem, p.n)
	for range count {
		shares, _ := Split(Random(), p.t, p.n)
		for i, s := range shares {
			out[i] = append(out[i], s.Y)
		}
	}
	sum := make([]Share, count)
	for _, values := range p.exchange(out, count) {
		for k, v := range values {
			sum[k] = sum[k].Add(v)
		}
	}
	return sum
}

// Equal reveals whether two secrets are the same, and nothing more: their
// difference times a random number is zero if they are, and otherwise a random
// number.
func (p *Party) Equal(a, b Share) bool {
	masked := p.Mul([]Share{Sub(a, b)}, p.Randoms(1))
	return p.Open(masked)[0] == 0
}

// Less shares whether a < b, where each is given as shared bits, the highest
// first. Going down the bits, "a is less" becomes true at the first that
// differs, if it is b that has the 1.
func (p *Party) Less(a, b []Share) Share {
	if len(a) != len(b) {
		p.err = errors.Join(p.err, errors.New("mpc: numbers of unequal width"))
		return 0
	}
	var less Share
	// 1 is a share of 1: the polynomial that is 1 everywhere.
	same := Share(1)
	for i := range a {
		both := p.Mul(a[i:i+1], b[i:i+1])[0]
		onlyB := Sub(b[i], both)
		differ := Sub(Add(a[i], b[i]), Scale(both, 2))
		next := p.Mul([]Share{same, same}, []Share{onlyB, differ})
		less, same = Add(less, next[0]), Sub(same, next[1])
	}
	return less
}

// ANCHOR_END: compare

// ANCHOR: run

// Run runs a program as every party at once and returns what they all got.
func Run(c Config, program func(*Party) []Elem) ([]Elem, Stats, error) {
	if c.Threshold < 0 || c.Parties < 2*c.Threshold+1 || c.Parties > maxParties {
		return nil, Stats{}, fmt.Errorf("mpc: %d parties cannot keep secrets from %d: there must be 2t+1, and at most %d", c.Parties, c.Threshold, maxParties)
	}
	n := c.Parties
	net := &network{links: make([][]chan []Elem, n), gone: make([]chan struct{}, n)}
	xs := make([]int, n)
	for i := range n {
		xs[i] = i + 1
		net.gone[i] = make(chan struct{})
		for range n {
			net.links[i] = append(net.links[i], make(chan []Elem, 1))
		}
	}
	weight := lagrange(xs)
	parties := make([]*Party, n)
	results := make([][]Elem, n)
	var wait sync.WaitGroup
	for i := range n {
		parties[i] = &Party{ID: i + 1, n: n, t: c.Threshold, net: net, weight: weight, lies: slices.Contains(c.Liars, i+1)}
		wait.Go(func() {
			defer close(net.gone[i])
			results[i] = program(parties[i])
		})
	}
	wait.Wait()
	stats := Stats{Rounds: parties[0].stats.Rounds}
	var result []Elem
	var err error
	honest := false
	for i, p := range parties {
		stats.Sent += p.stats.Sent
		if p.lies {
			continue
		}
		switch {
		case p.err != nil:
			err = p.err
		case !honest:
			result, honest = results[i], true
		case !slices.Equal(result, results[i]):
			err = errors.New("mpc: the parties disagree")
		}
	}
	rounds.Add(float64(stats.Rounds))
	elements.Add(float64(stats.Sent))
	if err != nil || !honest {
		return nil, stats, errors.Join(err, map[bool]error{false: errors.New("mpc: no honest party")}[honest])
	}
	return result, stats, nil
}

// ANCHOR_END: run
