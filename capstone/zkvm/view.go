package zkvm

// Instruction is one instruction as it was assembled, for programs that reason
// about programs. Which fields mean anything depends on the Op.
type Instruction struct {
	Op     string // the name it is written with
	D      int    // the register written
	A, B   int    // the registers read
	N      uint32 // the number of li
	Target int    // where a jump goes
}

// Instructions is the code, which ends with a halt.
func (p Program) Instructions() []Instruction {
	out := make([]Instruction, len(p.code))
	for i, in := range p.code {
		out[i] = Instruction{shapes[in.op].name, in.d, in.a, in.b, in.n, in.target}
	}
	return out
}

// Outputs is how many of the first registers the program outputs.
func (p Program) Outputs() int { return p.outputs }
