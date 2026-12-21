package sat

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
)

func build(cnf [][]int) *Solver {
	s := New()
	for _, c := range cnf {
		s.AddClause(c...)
	}
	return s
}

func satisfies(cnf [][]int, model []int) bool {
	val := map[int]bool{}
	for _, l := range model {
		val[l] = true
	}
	for _, c := range cnf {
		if !slices.ContainsFunc(c, func(l int) bool { return val[l] }) {
			return false
		}
	}
	return true
}

// brute tries every assignment of n variables.
func brute(n int, cnf [][]int) bool {
	for m := 0; m < 1<<n; m++ {
		ok := true
		for _, c := range cnf {
			if !slices.ContainsFunc(c, func(l int) bool { return (m>>(max(l, -l)-1)&1 == 1) == (l > 0) }) {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

func random3(rng *rand.Rand, n, m int) [][]int {
	cnf := make([][]int, m)
	for i := range cnf {
		for len(cnf[i]) < 3 {
			l := rng.IntN(n) + 1
			if rng.IntN(2) == 0 {
				l = -l
			}
			cnf[i] = append(cnf[i], l)
		}
	}
	return cnf
}

// solveAndCheck solves and verifies the answer itself: a model must satisfy
// the formula, and a refutation must replay.
func solveAndCheck(t *testing.T, s *Solver) Result {
	t.Helper()
	res := s.Solve()
	switch res {
	case Sat:
		if !satisfies(s.Clauses(), s.Model()) {
			t.Fatalf("model %v does not satisfy the formula", s.Model())
		}
	case Unsat:
		if err := CheckProof(s.Clauses(), s.Proof()); err != nil {
			t.Fatal(err)
		}
	default:
		t.Fatal("no answer")
	}
	return res
}

// Small random formulas around the threshold, where half are satisfiable, must
// agree with trying every assignment.
func TestAgainstBruteForce(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	var sat, unsat int
	for i := range 600 {
		n := 4 + i%9
		cnf := random3(rng, n, int(float64(n)*4.3))
		s := build(cnf)
		got := solveAndCheck(t, s)
		if want := brute(n, cnf); (got == Sat) != want {
			t.Fatalf("n=%d %v: solver says %v, brute force says %v", n, cnf, got, want)
		}
		if got == Sat {
			sat++
		} else {
			unsat++
		}
	}
	if sat < 100 || unsat < 100 {
		t.Fatalf("only %d satisfiable and %d unsatisfiable: the test does not cover both", sat, unsat)
	}
}

// Formulas with enough conflicts to restart and to throw learned clauses away,
// with the limit on kept clauses set low to force it.
func TestRestartsAndReduction(t *testing.T) {
	rng := rand.New(rand.NewPCG(3, 4))
	var reduced, restarted int
	for range 4 {
		s := build(random3(rng, 120, 512))
		s.maxLearnts = 30
		s.restartBase = 20
		solveAndCheck(t, s)
		st := s.Stats()
		reduced += st.Deleted
		restarted += st.Restarts
	}
	if reduced == 0 || restarted == 0 {
		t.Fatalf("deleted %d clauses and restarted %d times: the test reaches neither", reduced, restarted)
	}
}

// n+1 pigeons cannot sit in n holes, one to a hole, however clever the search.
func TestPigeonhole(t *testing.T) {
	for n := 2; n <= 6; n++ {
		s := New()
		v := func(p, h int) int { return p*n + h + 1 }
		for p := 0; p <= n; p++ {
			var c []int
			for h := range n {
				c = append(c, v(p, h))
			}
			s.AddClause(c...)
		}
		for h := range n {
			for p := 0; p <= n; p++ {
				for q := p + 1; q <= n; q++ {
					s.AddClause(-v(p, h), -v(q, h))
				}
			}
		}
		if solveAndCheck(t, s) != Unsat {
			t.Fatalf("%d pigeons in %d holes", n+1, n)
		}
	}
}

func TestSudoku(t *testing.T) {
	puzzle := "" +
		"53..7...." + "6..195..." + ".98....6." +
		"8...6...3" + "4..8.3..1" + "7...2...6" +
		".6....28." + "...419..5" + "....8..79"
	v := func(r, c, d int) int { return r*81 + c*9 + d }
	s := New()
	for r := range 9 {
		for c := range 9 {
			var cell []int
			for d := 1; d <= 9; d++ {
				cell = append(cell, v(r, c, d))
			}
			s.AddClause(cell...)
		}
	}
	at := func(group [][2]int) {
		for d := 1; d <= 9; d++ {
			var some []int
			for i, a := range group {
				some = append(some, v(a[0], a[1], d))
				for _, b := range group[i+1:] {
					s.AddClause(-v(a[0], a[1], d), -v(b[0], b[1], d))
				}
			}
			s.AddClause(some...)
		}
	}
	for i := range 9 {
		var row, col, box [][2]int
		for j := range 9 {
			row = append(row, [2]int{i, j})
			col = append(col, [2]int{j, i})
			box = append(box, [2]int{i/3*3 + j/3, i%3*3 + j%3})
		}
		at(row)
		at(col)
		at(box)
	}
	var given []int
	for i, ch := range puzzle {
		if ch != '.' {
			given = append(given, v(i/9, i%9, int(ch-'0')))
		}
	}
	if s.Solve(given...) != Sat {
		t.Fatal("the puzzle has a solution")
	}
	var grid []byte
	for r := range 9 {
		for c := range 9 {
			for d := 1; d <= 9; d++ {
				if ok, _ := s.Value(v(r, c, d)); ok {
					grid = append(grid, byte('0'+d))
				}
			}
		}
	}
	const want = "534678912672195348198342567859761423426853791713924856961537284287419635345286179"
	if string(grid) != want {
		t.Fatalf("got %s", grid)
	}
}

// Solutions are counted by adding a clause that rules out each one found, so
// this also checks that clauses may be added between calls.
func TestQueensCount(t *testing.T) {
	for n, want := range map[int]int{4: 2, 5: 10, 6: 4} {
		s := New()
		v := func(r, c int) int { return r*n + c + 1 }
		for r := range n {
			var row []int
			for c := range n {
				row = append(row, v(r, c))
			}
			s.AddClause(row...)
		}
		for a := range n * n {
			for b := a + 1; b < n*n; b++ {
				r1, c1, r2, c2 := a/n, a%n, b/n, b%n
				if r1 == r2 || c1 == c2 || r1-c1 == r2-c2 || r1+c1 == r2+c2 {
					s.AddClause(-(a + 1), -(b + 1))
				}
			}
		}
		count := 0
		for s.Solve() == Sat {
			count++
			var block []int
			for _, l := range s.Model() {
				if l > 0 {
					block = append(block, -l)
				}
			}
			s.AddClause(block...)
		}
		if count != want {
			t.Fatalf("%d queens: %d solutions, want %d", n, count, want)
		}
		if err := CheckProof(s.Clauses(), s.Proof()); err != nil {
			t.Fatalf("%d queens: %v", n, err)
		}
	}
}

func TestAssumptions(t *testing.T) {
	// a -> b, b -> c, and d is free.
	s := build([][]int{{-1, 2}, {-2, 3}})
	if s.Solve(1, -3) != Unsat {
		t.Fatal("1 and -3 contradict through the implications")
	}
	core := s.Core()
	slices.Sort(core)
	if !slices.Equal(core, []int{-3, 1}) {
		t.Fatalf("core %v, want just 1 and -3", core)
	}
	// The same solver is still usable, and the assumptions left no trace.
	if s.Solve(1, 4) != Sat {
		t.Fatal("1 and 4 are consistent")
	}
	if m := s.Model(); !satisfies(s.Clauses(), m) || m[0] < 0 || m[2] < 0 || m[3] < 0 {
		t.Fatalf("model %v ignores the assumptions", m)
	}
	if s.Solve(2, -2) != Unsat {
		t.Fatal("2 and -2")
	}
	if s.Solve() != Sat {
		t.Fatal("the formula itself is satisfiable")
	}
}

// When assumptions fail, the core alone must also fail.
func TestCoreIsSufficient(t *testing.T) {
	rng := rand.New(rand.NewPCG(5, 6))
	checked := 0
	for range 300 {
		n := 10
		cnf := random3(rng, n, 30)
		s := build(cnf)
		var as []int
		for _, v := range rng.Perm(n)[:6] {
			as = append(as, (v+1)*(1-2*rng.IntN(2)))
		}
		if s.Solve(as...) != Unsat || len(s.Core()) == 0 {
			continue
		}
		checked++
		for _, c := range s.Core() {
			if !slices.Contains(as, c) {
				t.Fatalf("core %v has %d, which was not assumed", s.Core(), c)
			}
		}
		if build(cnf).Solve(s.Core()...) != Unsat {
			t.Fatalf("core %v does not fail by itself", s.Core())
		}
	}
	if checked < 30 {
		t.Fatalf("only %d cores checked", checked)
	}
}

func TestConflictLimit(t *testing.T) {
	s := New()
	n := 8
	v := func(p, h int) int { return p*n + h + 1 }
	for p := 0; p <= n; p++ {
		var c []int
		for h := range n {
			c = append(c, v(p, h))
		}
		s.AddClause(c...)
	}
	for h := range n {
		for p := 0; p <= n; p++ {
			for q := p + 1; q <= n; q++ {
				s.AddClause(-v(p, h), -v(q, h))
			}
		}
	}
	s.ConflictLimit = 50
	if r := s.Solve(); r != Unknown {
		t.Fatalf("got %v within 50 conflicts", r)
	}
	if c := s.Stats().Conflicts; c < 50 || c > 60 {
		t.Fatalf("%d conflicts for a limit of 50", c)
	}
}

func TestTrivial(t *testing.T) {
	if New().Solve() != Sat {
		t.Fatal("no clauses")
	}
	s := New()
	if s.AddClause(); s.Solve() != Unsat {
		t.Fatal("the empty clause")
	}
	if err := CheckProof(s.Clauses(), s.Proof()); err != nil {
		t.Fatal(err)
	}
	s = New()
	s.AddClause(1)
	if s.AddClause(-1) || s.Solve() != Unsat {
		t.Fatal("1 and -1")
	}
	if err := CheckProof(s.Clauses(), s.Proof()); err != nil {
		t.Fatal(err)
	}
	s = build([][]int{{1, 1, -2}, {2, -2}, {3, 3}})
	if s.Solve() != Sat || !satisfies(s.Clauses(), s.Model()) {
		t.Fatal("repeats and tautologies")
	}
	if _, err := New().Value(1); err == nil {
		t.Fatal("a value without a model")
	}
}

// A proof checker that accepts anything proves nothing, so give it proofs that
// are wrong.
func TestCheckerRejects(t *testing.T) {
	rng := rand.New(rand.NewPCG(7, 8))
	var s *Solver
	for {
		s = build(random3(rng, 40, 200))
		if s.Solve() == Unsat && len(s.Proof()) > 5 {
			break
		}
	}
	good, cnf := s.Proof(), s.Clauses()
	if err := CheckProof(cnf, good); err != nil {
		t.Fatal(err)
	}
	if CheckProof(cnf, good[:len(good)-1]) == nil {
		t.Error("a proof without the empty clause")
	}
	if CheckProof(cnf, [][]int{{}}) == nil {
		t.Error("the empty clause with nothing before it")
	}
	if CheckProof(cnf, [][]int{{1}, {}}) == nil {
		t.Error("a unit that does not follow")
	}
	// Each step in turn, replaced by a shorter clause that does not follow.
	rejected := 0
	for i, step := range good[:len(good)-1] {
		if len(step) < 2 {
			continue
		}
		bad := slices.Clone(good)
		bad[i] = step[:1]
		if CheckProof(cnf, bad) != nil {
			rejected++
		}
	}
	if rejected == 0 {
		t.Error("no truncated step was caught")
	}
}

func TestDIMACS(t *testing.T) {
	src := "c a comment\np cnf 3 3\n1 -2\n0 2 3 0\n-1 -3 0\n"
	s, err := ParseDIMACS(strings.NewReader(src))
	if err != nil {
		t.Fatal(err)
	}
	if s.NumVars() != 3 || s.NumClauses() != 3 || solveAndCheck(t, s) != Sat {
		t.Fatalf("%d variables, %d clauses", s.NumVars(), s.NumClauses())
	}
	var buf bytes.Buffer
	if err := s.WriteDIMACS(&buf); err != nil {
		t.Fatal(err)
	}
	again, err := ParseDIMACS(&buf)
	if err != nil || !slices.EqualFunc(again.Clauses(), s.Clauses(), slices.Equal) {
		t.Fatalf("round trip: %v", err)
	}
	if _, err := ParseDIMACS(strings.NewReader("p cnf 2 1\n1 2 0\n%\n0\n")); err != nil {
		t.Fatalf("SATLIB ending: %v", err)
	}
	for _, bad := range []string{
		"", "1 2 0\n", "p cnf 2 1\n1 3 0\n", "p cnf 2 2\n1 0\n", "p cnf 2 1\n1 2\n",
		"p cnf 2 1\n1 x 0\n", "p dnf 2 1\n", "p cnf 2 1\np cnf 2 1\n",
	} {
		if _, err := ParseDIMACS(strings.NewReader(bad)); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

func TestLuby(t *testing.T) {
	var got []float64
	for i := range 15 {
		got = append(got, luby(2, i))
	}
	want := []float64{1, 1, 2, 1, 1, 2, 4, 1, 1, 2, 1, 1, 2, 4, 8}
	if !slices.Equal(got, want) {
		t.Fatalf("%v", got)
	}
}

// Whatever bytes it is given, the solver agrees with brute force on the
// formula they make.
func FuzzSolve(f *testing.F) {
	f.Add([]byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12})
	f.Add([]byte("an unsatisfiable-looking seed with some length to it"))
	f.Fuzz(func(t *testing.T, data []byte) {
		const n = 6
		var cnf [][]int
		for i := 0; i+2 < len(data) && len(cnf) < 40; i += 3 {
			var c []int
			for _, b := range data[i : i+3] {
				l := int(b%n) + 1
				if b&0x80 != 0 {
					l = -l
				}
				c = append(c, l)
			}
			cnf = append(cnf, c)
		}
		s := build(cnf)
		got := solveAndCheck(t, s)
		if want := brute(n, cnf); (got == Sat) != want {
			t.Fatalf("%v: solver %v, brute force %v", cnf, got, want)
		}
	})
}

func Example() {
	s := New()
	s.AddClause(1, 2)   // a or b
	s.AddClause(-1, 3)  // a implies c
	s.AddClause(-2, 3)  // b implies c
	s.AddClause(-3, -1) // not both c and a
	fmt.Println(s.Solve(), s.Model())
	fmt.Println(s.Solve(-2))
	// Output:
	// SATISFIABLE [-1 2 3]
	// UNSATISFIABLE
}
