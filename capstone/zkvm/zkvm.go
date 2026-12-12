package zkvm

import (
	"errors"

	"github.com/muratcanozdemir/data_structures/capstone/stark"
)

// Claim is what a proof shows: that the program, started with the inputs in its
// first registers and zeros elsewhere, halted with the outputs in its registers,
// having had some secrets.
type Claim struct {
	Inputs  []uint32          `json:"inputs"`
	Outputs [Registers]uint32 `json:"outputs"`
	Steps   int               `json:"steps"` // rows proved, at least as many as ran
}

// Prove runs the program and proves the run.
func Prove(p Program, inputs, secrets []uint32) (Claim, *stark.Proof, error) {
	steps, err := p.execute(inputs, secrets)
	if err != nil {
		return Claim{}, nil, err
	}
	claim := Claim{inputs, steps[len(steps)-1].registers, len(steps)}
	proof, err := stark.Prove(p.air(claim.Steps, claim.Inputs, claim.Outputs), p.trace(steps))
	return claim, proof, err
}

// Verify checks a claim about a program without running it.
func Verify(p Program, claim Claim, proof *stark.Proof) error {
	if len(p.code) == 0 || len(claim.Inputs) > Registers || claim.Steps < minLength || claim.Steps > MaxSteps ||
		claim.Steps&(claim.Steps-1) != 0 {
		return errors.New("zkvm: bad claim")
	}
	return stark.Verify(p.air(claim.Steps, claim.Inputs, claim.Outputs), claim.Steps, proof)
}
