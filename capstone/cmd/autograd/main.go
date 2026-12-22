// Command autograd trains a small transformer from nothing. With no arguments
// it teaches one to reverse strings, with attention and without. With -file it
// learns the characters of a text and writes more like it.
package main

import (
	"flag"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"slices"
	"strings"

	"github.com/muratcanozdemir/data_structures/capstone/autograd"
	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
)

func main() {
	defer telemetry.Report()
	file := flag.String("file", "", "a text to learn")
	n := flag.Int("steps", 400, "steps of training")
	flag.Parse()
	if err := command(*file, *n, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "autograd:", err)
		os.Exit(1)
	}
}

func command(file string, steps int, w io.Writer) error {
	if steps < 1 {
		return fmt.Errorf("%d steps", steps)
	}
	if file == "" {
		return reverse(steps, w)
	}
	text, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	return imitate(string(text), steps, w)
}

const (
	alphabet = "abcdefgh"
	length   = 5
)

// reversal is letters, ">", and the letters backwards.
func reversal(rng *rand.Rand) autograd.Example {
	full := make([]int, 2*length+1)
	full[length] = len(alphabet)
	for i := range length {
		full[i] = rng.IntN(len(alphabet))
		full[2*length-i] = full[i]
	}
	e := autograd.Example{Tokens: full[:2*length]}
	for i := range e.Tokens {
		if i < length {
			e.Targets = append(e.Targets, -1) // the letters are random: nothing to learn
		} else {
			e.Targets = append(e.Targets, full[i+1])
		}
	}
	return e
}

func spell(ids []int) string {
	var out strings.Builder
	for _, id := range ids {
		out.WriteByte((alphabet + ">")[id])
	}
	return out.String()
}

// train runs the steps, showing the loss now and then.
func train(m *autograd.Model, steps int, rate float64, example func() autograd.Example, w io.Writer) error {
	tr := &autograd.Trainer{Model: m, Rate: rate}
	for step := 1; step <= steps; step++ {
		batch := make([]autograd.Example, 8)
		for i := range batch {
			batch[i] = example()
		}
		loss, err := tr.Step(batch)
		if err != nil {
			return err
		}
		if step == 1 || step%max(1, steps/4) == 0 {
			fmt.Fprintf(w, "  step %4d  loss %.3f\n", step, loss)
		}
	}
	return nil
}

func reverse(steps int, w io.Writer) error {
	for _, without := range []bool{false, true} {
		m, err := autograd.NewModel(autograd.Config{Vocabulary: len(alphabet) + 1, Context: 2 * length, Dim: 32, Heads: 2, Layers: 2, NoAttention: without})
		if err != nil {
			return err
		}
		name := "with attention"
		if without {
			name = "without attention"
		}
		fmt.Fprintf(w, "reversing %d letters, %s, %d parameters:\n", length, name, m.Parameters())
		rng := rand.New(rand.NewPCG(1, 1))
		if err := train(m, steps, 0.01, func() autograd.Example { return reversal(rng) }, w); err != nil {
			return err
		}
		right, shown := 0, ""
		for range 200 {
			e := reversal(rng)
			got := m.Generate(e.Tokens[:length+1], length, 0, nil)
			if slices.Equal(got, e.Targets[length:]) {
				right++
			}
			shown = spell(e.Tokens[:length]) + " > " + spell(got)
		}
		fmt.Fprintf(w, "  %d of 200 new strings reversed; the last: %s\n", right, shown)
	}
	return nil
}

func imitate(text string, steps int, w io.Writer) error {
	const context = 32
	// The vocabulary is the characters that occur.
	chars := []rune(text)
	if len(chars) <= context {
		return fmt.Errorf("the text has %d characters, and more than %d are needed", len(chars), context)
	}
	vocabulary := slices.Clone(chars)
	slices.Sort(vocabulary)
	vocabulary = slices.Compact(vocabulary)
	if len(vocabulary) < 2 {
		return fmt.Errorf("the text is one character over and over")
	}
	ids := make([]int, len(chars))
	for i, c := range chars {
		ids[i], _ = slices.BinarySearch(vocabulary, c)
	}
	m, err := autograd.NewModel(autograd.Config{Vocabulary: len(vocabulary), Context: context, Dim: 32, Heads: 4, Layers: 2})
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "%d characters, %d different; %d parameters\n", len(chars), len(vocabulary), m.Parameters())
	rng := rand.New(rand.NewPCG(1, 1))
	err = train(m, steps, 0.005, func() autograd.Example {
		at := rng.IntN(len(ids) - context)
		return autograd.Example{Tokens: ids[at : at+context], Targets: ids[at+1 : at+context+1]}
	}, w)
	if err != nil {
		return err
	}
	var out strings.Builder
	for _, id := range m.Generate(ids[:context], 200, 0.7, rng) {
		out.WriteRune(vocabulary[id])
	}
	fmt.Fprintf(w, "it writes:\n%s\n", out.String())
	return nil
}
