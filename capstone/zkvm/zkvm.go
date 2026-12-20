package zkvm

import (
	"errors"

	"context"
	"github.com/muratcanozdemir/data_structures/capstone/stark"
)

// Claim is what a proof shows: that the program, started with the inputs in its
// first registers and zeros elsewhere, halted with the outputs in them, having
// had some secrets.
type Claim struct {
	Inputs  []uint32 `json:"inputs"`
	Outputs []uint32 `json:"outputs"`
	Steps   int      `json:"steps"` // rows proved, at least as many as ran
}

// Prove runs the program and proves the run.
func Prove(p Program, inputs, secrets []uint32) (_ Claim, _ *stark.Proof, err error) {
	_, end := proofs.Trace(context.Background())
	defer end(&err)
	steps, err := p.execute(inputs, secrets)
	if err != nil {
		return Claim{}, nil, err
	}
	claim := Claim{inputs, p.out(steps), len(steps)}
	proof, err := stark.Prove(p.air(claim.Steps, claim.Inputs, claim.Outputs), p.trace(steps))
	return claim, proof, err
}

// Soundness is how many bits stand between a forger and a false claim of this
// many steps.
func Soundness(p Program, steps int) (float64, error) {
	return stark.Soundness(p.air(steps, nil, make([]uint32, p.outputs)), steps)
}

// Verify checks a claim about a program without running it.
func Verify(p Program, claim Claim, proof *stark.Proof) (err error) {
	_, end := verifications.Trace(context.Background())
	defer end(&err)
	if len(p.code) == 0 || len(claim.Inputs) > Registers || len(claim.Outputs) != p.outputs || claim.Steps < minLength || claim.Steps > MaxSteps ||
		claim.Steps&(claim.Steps-1) != 0 {
		return errors.New("zkvm: bad claim")
	}
	return stark.Verify(p.air(claim.Steps, claim.Inputs, claim.Outputs), claim.Steps, proof)
}
