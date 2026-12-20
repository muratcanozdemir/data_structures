// Command zkvm runs a program, proves a run, or checks a proof.
//
//	zkvm prove -program zkvm/programs/factor.asm -in 2021027 -secret 1009,2003 -proof p.json
//	zkvm verify -program zkvm/programs/factor.asm -proof p.json
//
// A program ending in .zk is the typed language of package zkc, compiled first:
//
//	zkvm run -program zkc/programs/fib.zk -in 20
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/stark"
	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
	"github.com/muratcanozdemir/data_structures/capstone/zkc"
	"github.com/muratcanozdemir/data_structures/capstone/zkvm"
)

// file is what a prover hands to a verifier, who has the program already.
type file struct {
	Claim zkvm.Claim   `json:"claim"`
	Proof *stark.Proof `json:"proof"`
}

func main() {
	defer telemetry.Report()
	if err := run(os.Args[1:]); err != nil {
		log.Fatal(err)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: zkvm run|prove|verify -program file.asm [flags]")
	}
	flags := flag.NewFlagSet(args[0], flag.ExitOnError)
	path := flags.String("program", "", "assembly file")
	in := flags.String("in", "", "public inputs, separated by commas")
	secret := flags.String("secret", "", "numbers only the prover knows, separated by commas")
	out := flags.String("proof", "proof.json", "file of the claim and its proof")
	flags.Parse(args[1:])

	source, err := os.ReadFile(*path)
	if err != nil {
		return err
	}
	var program zkvm.Program
	if strings.HasSuffix(*path, ".zk") {
		program, err = zkc.Build(string(source))
	} else {
		program, err = zkvm.Parse(string(source))
	}
	if err != nil {
		return err
	}
	inputs, err := numbers(*in)
	if err != nil {
		return err
	}
	secrets, err := numbers(*secret)
	if err != nil {
		return err
	}
	switch args[0] {
	case "run":
		outputs, err := program.Run(inputs, secrets)
		if err != nil {
			return err
		}
		fmt.Println("outputs", outputs)
	case "prove":
		start := time.Now()
		claim, proof, err := zkvm.Prove(program, inputs, secrets)
		if err != nil {
			return err
		}
		data, err := json.Marshal(file{claim, proof})
		if err != nil {
			return err
		}
		fmt.Printf("inputs %v gave outputs %v within %d steps\n", claim.Inputs, claim.Outputs, claim.Steps)
		fmt.Printf("proved in %v: %d bytes in %s\n", time.Since(start).Round(time.Millisecond), len(data), *out)
		return os.WriteFile(*out, data, 0o644)
	case "verify":
		data, err := os.ReadFile(*out)
		if err != nil {
			return err
		}
		var f file
		if err := json.Unmarshal(data, &f); err != nil {
			return err
		}
		start := time.Now()
		if err := zkvm.Verify(program, f.Claim, f.Proof); err != nil {
			return err
		}
		bits, err := zkvm.Soundness(program, f.Claim.Steps)
		if err != nil {
			return err
		}
		fmt.Printf("verified in %v, %.0f bits: inputs %v gave outputs %v within %d steps\n",
			time.Since(start).Round(time.Millisecond), bits, f.Claim.Inputs, f.Claim.Outputs, f.Claim.Steps)
	default:
		return fmt.Errorf("no command %q", args[0])
	}
	return nil
}

func numbers(list string) ([]uint32, error) {
	if list == "" {
		return nil, nil
	}
	var out []uint32
	for word := range strings.SplitSeq(list, ",") {
		n, err := strconv.ParseUint(strings.TrimSpace(word), 0, 32)
		if err != nil {
			return nil, fmt.Errorf("%q is not a 32-bit number", word)
		}
		out = append(out, uint32(n))
	}
	return out, nil
}
