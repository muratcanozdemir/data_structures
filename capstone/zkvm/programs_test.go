package zkvm

import (
	"math/rand/v2"
	"os"
	"slices"
	"testing"
)

func program(t *testing.T, name string) Program {
	t.Helper()
	source, err := os.ReadFile("programs/" + name + ".asm")
	if err != nil {
		t.Fatal(err)
	}
	return parse(t, string(source))
}

func TestPrograms(t *testing.T) {
	run := func(p Program, inputs, secrets []uint32, want ...uint32) {
		t.Helper()
		got, err := p.Run(inputs, secrets)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("inputs %v, secrets %v: got %v, %v, want %v", inputs, secrets, got, err, want)
		}
	}
	fib := program(t, "fib")
	for n, want := range []uint32{0, 1, 1, 2, 3, 5, 8, 13} {
		run(fib, []uint32{uint32(n)}, nil, want)
	}
	run(fib, []uint32{48}, nil, 512559680) // 4807526976 modulo 2^32

	factor := program(t, "factor")
	const n = 1009 * 2003
	run(factor, []uint32{n}, []uint32{1009, 2003}, 1)
	run(factor, []uint32{n}, []uint32{1009, 2002}, 0)
	run(factor, []uint32{n}, []uint32{1, n}, 0)
	// 3 * 1431655766 is 2 more than 2^32.
	run(factor, []uint32{2}, []uint32{3, 1431655766}, 0)

	sort := program(t, "sort")
	r := rand.New(rand.NewPCG(3, 4))
	for count := 1; count <= 24; count++ {
		numbers := make([]uint32, count)
		for i := range numbers {
			numbers[i] = r.Uint32N(50) * 0x05000000
		}
		ordered := slices.Sorted(slices.Values(numbers))
		run(sort, []uint32{uint32(count)}, numbers, ordered[0], ordered[(count-1)/2], ordered[count-1])
	}
}
