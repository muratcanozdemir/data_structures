package sat

import (
	"bufio"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// ParseDIMACS reads a formula in the DIMACS CNF format used by solver
// competitions: comment lines starting with c, a line "p cnf <variables>
// <clauses>", then clauses as integers, each ended by 0, which may run over
// several lines.
func ParseDIMACS(r io.Reader) (*Solver, error) {
	s := New()
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 1<<20), 1<<26)
	var cur []int
	vars, want, header := 0, 0, false
	got := 0
scan:
	for line := 1; sc.Scan(); line++ {
		text := strings.TrimSpace(sc.Text())
		switch {
		case text == "" || text[0] == 'c':
			continue
		case text[0] == '%': // some benchmark files end with "%" and a stray "0"
			break scan
		case text[0] == 'p':
			f := strings.Fields(text)
			if header || len(f) != 4 || f[1] != "cnf" {
				return nil, fmt.Errorf("sat: line %d: want \"p cnf <variables> <clauses>\"", line)
			}
			var err1, err2 error
			vars, err1 = strconv.Atoi(f[2])
			want, err2 = strconv.Atoi(f[3])
			if err1 != nil || err2 != nil || vars < 0 || want < 0 || vars > 1<<24 {
				return nil, fmt.Errorf("sat: line %d: bad counts", line)
			}
			header = true
			for range vars {
				s.newVar()
			}
			continue
		}
		for w := range strings.FieldsSeq(text) {
			n, err := strconv.Atoi(w)
			if err != nil {
				return nil, fmt.Errorf("sat: line %d: %q is not an integer", line, w)
			}
			if !header {
				return nil, fmt.Errorf("sat: line %d: clause before the \"p cnf\" line", line)
			}
			if n == 0 {
				s.AddClause(cur...)
				cur = cur[:0]
				got++
				continue
			}
			if max(n, -n) > vars {
				return nil, fmt.Errorf("sat: line %d: literal %d is beyond the %d variables", line, n, vars)
			}
			cur = append(cur, n)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if len(cur) > 0 {
		return nil, fmt.Errorf("sat: the last clause has no ending 0")
	}
	if !header {
		return nil, fmt.Errorf("sat: no \"p cnf\" line")
	}
	if got != want {
		return nil, fmt.Errorf("sat: the header promises %d clauses and the file has %d", want, got)
	}
	return s, nil
}

// WriteDIMACS writes the clauses that were added.
func (s *Solver) WriteDIMACS(w io.Writer) error {
	bw := bufio.NewWriter(w)
	fmt.Fprintf(bw, "p cnf %d %d\n", s.NumVars(), s.NumClauses())
	for _, c := range s.original {
		for _, l := range c {
			fmt.Fprintf(bw, "%d ", l)
		}
		fmt.Fprintln(bw, 0)
	}
	return bw.Flush()
}
