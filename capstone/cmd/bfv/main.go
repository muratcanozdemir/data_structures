// Command bfv computes on encrypted numbers: it encrypts two lists, has a
// "server" that holds no key add and multiply them, and decrypts what comes
// back, showing how much room for noise is left.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/muratcanozdemir/data_structures/capstone/bfv"
	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
)

func main() {
	defer telemetry.Report()
	x := flag.String("x", "12,7,100,3", "numbers, up to 65536 each")
	y := flag.String("y", "5,6,250,0", "as many again")
	flag.Parse()
	if err := command(*x, *y, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "bfv:", err)
		os.Exit(1)
	}
}

func numbers(list string) ([]uint64, error) {
	var out []uint64
	for _, field := range strings.Split(list, ",") {
		n, err := strconv.ParseUint(strings.TrimSpace(field), 10, 16)
		if err != nil {
			return nil, fmt.Errorf("%q is not a number up to 65535", field)
		}
		out = append(out, n)
	}
	return out, nil
}

func command(x, y string, w io.Writer) error {
	a, err := numbers(x)
	if err != nil {
		return err
	}
	b, err := numbers(y)
	if err != nil {
		return err
	}
	if len(a) != len(b) {
		return fmt.Errorf("%d numbers and %d", len(a), len(b))
	}
	s, err := bfv.New(bfv.Default)
	if err != nil {
		return err
	}
	sk, pk, rk := s.Keys()
	pa, err := s.Encode(a)
	if err != nil {
		return err
	}
	pb, err := s.Encode(b)
	if err != nil {
		return err
	}
	ca, cb := s.Encrypt(pk, pa), s.Encrypt(pk, pb)
	product, err := s.Mul(ca, cb, rk)
	if err != nil {
		return err
	}
	again, err := s.Mul(product, ca, rk)
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "  %-14s %-28s %s\n", "", "decrypted, modulo 65537", "noise budget")
	for _, step := range []struct {
		name string
		ct   bfv.Ciphertext
	}{
		{"x", ca},
		{"x + y", s.Add(ca, cb)},
		{"x + known y", s.AddPlain(ca, pb)},
		{"x * known y", s.MulPlain(ca, pb)},
		{"x * y", product},
		{"x * y * x", again},
	} {
		got, err := s.Decode(s.Decrypt(sk, step.ct))
		if err != nil {
			return err
		}
		budget := s.Budget(sk, step.ct)
		shown := fmt.Sprint(got[:len(a)])
		if budget == 0 {
			shown = "lost in the noise"
		}
		fmt.Fprintf(w, "  %-14s %-28s %d bits\n", step.name, shown, budget)
	}
	return nil
}
