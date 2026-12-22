package mpc

import (
	"errors"
	"math/bits"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/muratcanozdemir/data_structures/capstone/stark"
)

func split(t *testing.T, secret Elem, threshold, n int) []Point {
	t.Helper()
	shares, err := Split(secret, threshold, n)
	if err != nil {
		t.Fatal(err)
	}
	return shares
}

func TestShares(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 1))
	for range 300 {
		n := 1 + rng.IntN(12)
		threshold := rng.IntN(n)
		secret := Elem(rng.Uint64N(stark.P))
		shares := split(t, secret, threshold, n)
		rng.Shuffle(n, func(i, j int) { shares[i], shares[j] = shares[j], shares[i] })
		for k := threshold + 1; k <= n; k++ {
			if got := Combine(shares[:k]); got != secret {
				t.Fatalf("%d of %d, threshold %d: %d, want %d", k, n, threshold, got, secret)
			}
		}
		// t shares are consistent with any secret at all: with the point
		// (0, guess) added they are still t+1 points, and so some polynomial.
		// Of the t shares and a guess, the secret is the guess.
		guess := Elem(rng.Uint64N(stark.P))
		if got := Combine(append([]Point{{0, guess}}, shares[:threshold]...)); got != guess {
			t.Fatalf("threshold %d: %d, want %d", threshold, got, guess)
		}
	}
	for _, bad := range [][2]int{{-1, 3}, {3, 3}, {0, 0}} {
		if _, err := Split(1, bad[0], bad[1]); err == nil {
			t.Error(bad)
		}
	}
}

func TestCorrect(t *testing.T) {
	rng := rand.New(rand.NewPCG(2, 2))
	refused := 0
	for range 2000 {
		n := 1 + rng.IntN(14)
		threshold := rng.IntN(n)
		e := (n - threshold - 1) / 2
		secret := Elem(rng.Uint64N(stark.P))
		shares := split(t, secret, threshold, n)
		// Spoil some: sometimes more than can be corrected.
		spoil := rng.IntN(e + 3)
		var spoiled []int
		for _, i := range rng.Perm(n)[:min(spoil, n)] {
			shares[i].Y = shares[i].Y.Add(Elem(1 + rng.Uint64N(stark.P-1)))
			spoiled = append(spoiled, i+1)
		}
		slices.Sort(spoiled)
		got, wrong, err := Correct(shares, threshold)
		switch {
		case len(spoiled) <= e:
			if err != nil || got != secret || !slices.Equal(wrong, spoiled) {
				t.Fatalf("n %d t %d spoiled %v: %d %v %v", n, threshold, spoiled, got, wrong, err)
			}
		case err != nil:
			if !errors.Is(err, ErrTooManyWrong) {
				t.Fatal(err)
			}
			refused++
		case len(wrong) > e:
			t.Fatalf("n %d t %d: claims to have corrected %v", n, threshold, wrong)
		}
	}
	if refused < 100 {
		t.Errorf("only %d refused", refused)
	}
	if _, _, err := Correct(nil, 0); err == nil {
		t.Error("no shares were enough")
	}
}

// Random arithmetic on secrets of several parties gives what it gives on the
// numbers themselves.
func TestAgainstPlain(t *testing.T) {
	rng := rand.New(rand.NewPCG(3, 3))
	for trial := range 60 {
		threshold := rng.IntN(3)
		c := Config{Parties: 2*threshold + 1 + rng.IntN(3), Threshold: threshold}
		values := make([]Elem, c.Parties)
		for i := range values {
			values[i] = Elem(rng.Uint64N(stark.P))
		}
		type step struct{ op, a, b int }
		var steps []step
		plain := slices.Clone(values)
		for range 12 {
			s := step{rng.IntN(5), rng.IntN(len(plain)), rng.IntN(len(plain))}
			steps = append(steps, s)
			a, b := plain[s.a], plain[s.b]
			plain = append(plain, [...]Elem{a.Add(b), a.Sub(b), a.Mul(b), a.Mul(7), a.Add(7)}[s.op])
		}
		got, stats, err := Run(c, func(p *Party) []Elem {
			var shared []Share
			for owner := 1; owner <= c.Parties; owner++ {
				var mine []Elem
				if p.ID == owner {
					mine = values[owner-1 : owner]
				}
				shared = append(shared, p.Input(owner, 1, mine)...)
			}
			for _, s := range steps {
				a, b := shared[s.a], shared[s.b]
				var next Share
				switch s.op {
				case 0:
					next = Add(a, b)
				case 1:
					next = Sub(a, b)
				case 2:
					next = p.Mul([]Share{a}, []Share{b})[0]
				case 3:
					next = Scale(a, 7)
				case 4:
					next = AddConst(a, 7)
				}
				shared = append(shared, next)
			}
			return p.Open(shared)
		})
		if err != nil || !slices.Equal(got, plain) {
			t.Fatalf("trial %d, %+v: %v %v, want %v", trial, c, got, err, plain)
		}
		if stats.Rounds < c.Parties+1 || stats.Sent == 0 && c.Parties > 1 {
			t.Fatalf("%+v", stats)
		}
	}
}

// number shares a party's number as bits, the highest first.
func number(p *Party, owner int, v uint32) []Share {
	var mine []Elem
	if p.ID == owner {
		for i := 31; i >= 0; i-- {
			mine = append(mine, Elem(v>>i&1))
		}
	}
	return p.Input(owner, 32, mine)
}

func TestCompare(t *testing.T) {
	rng := rand.New(rand.NewPCG(4, 4))
	for trial := range 40 {
		a, b := rng.Uint32(), rng.Uint32()
		switch trial % 4 {
		case 0:
			b = a
		case 1:
			b = a ^ 1<<rng.IntN(32)
		}
		got, _, err := Run(Config{Parties: 3, Threshold: 1}, func(p *Party) []Elem {
			x, y := number(p, 1, a), number(p, 2, b)
			out := p.Open([]Share{p.Less(x, y), p.Less(y, x)})
			equal := Elem(0)
			if p.Equal(x[31], y[31]) {
				equal = 1
			}
			return append(out, equal)
		})
		want := []Elem{0, 0, Elem(1 - bits.OnesCount32((a^b)&1))}
		if a < b {
			want[0] = 1
		}
		if b < a {
			want[1] = 1
		}
		if err != nil || !slices.Equal(got, want) {
			t.Fatalf("%d, %d: %v %v, want %v", a, b, got, err, want)
		}
	}
}

func TestLiars(t *testing.T) {
	sum := func(p *Party) []Elem {
		var x, y []Elem
		if p.ID == 1 {
			x = []Elem{20}
		}
		if p.ID == 2 {
			y = []Elem{22}
		}
		return p.Open([]Share{Add(p.Input(1, 1, x)[0], p.Input(2, 1, y)[0])})
	}
	// Seven parties with threshold 2 can correct two liars, not three.
	got, _, err := Run(Config{Parties: 7, Threshold: 2, Liars: []int{1, 5}}, sum)
	if err != nil || !slices.Equal(got, []Elem{42}) {
		t.Fatal(got, err)
	}
	if _, _, err := Run(Config{Parties: 7, Threshold: 2, Liars: []int{3, 4, 5}}, sum); !errors.Is(err, ErrTooManyWrong) {
		t.Error("three liars:", err)
	}
	if _, _, err := Run(Config{Parties: 1, Liars: []int{1}}, func(*Party) []Elem { return nil }); err == nil {
		t.Error("a run with nobody honest")
	}
}

// Mistakes in a program end in an error, not a hang.
func TestMisuse(t *testing.T) {
	three := Config{Parties: 3, Threshold: 1}
	for name, program := range map[string]func(*Party) []Elem{
		"wrong count":    func(p *Party) []Elem { return p.Input(1, 2, []Elem{1}) },
		"no such owner":  func(p *Party) []Elem { return p.Input(9, 1, nil) },
		"unequal":        func(p *Party) []Elem { return p.Mul([]Share{1}, nil) },
		"unequal widths": func(p *Party) []Elem { return []Elem{p.Less([]Share{1}, nil)} },
		"one party stops early": func(p *Party) []Elem {
			if p.ID == 2 {
				return nil
			}
			return p.Open(p.Randoms(1))
		},
		"parties disagree": func(p *Party) []Elem { return []Elem{Elem(p.ID)} },
	} {
		if _, _, err := Run(three, program); err == nil {
			t.Error(name, "was accepted")
		}
	}
	for _, c := range []Config{{Parties: 2, Threshold: 1}, {Parties: 3, Threshold: -1}, {Parties: 100}} {
		if _, _, err := Run(c, func(*Party) []Elem { return nil }); err == nil {
			t.Error(c)
		}
	}
}
