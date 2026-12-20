package sigma

import (
	"errors"
	"math/big"

	"context"
	"github.com/muratcanozdemir/data_structures/capstone/transcript"
)

// AmountBits bounds every amount in a transfer. With at most MaxParts on each
// side, their sums are far below q and cannot wrap around it.
const (
	AmountBits = 32
	MaxParts   = 16
)

// ANCHOR: transfer

// Transfer spends some committed amounts and creates others, hiding them all.
// Only the fee is public. It shows that nothing was made out of nothing:
// inputs = outputs + fee, with no output negative.
type Transfer struct {
	Inputs  []*big.Int   `json:"inputs"`
	Outputs []*big.Int   `json:"outputs"`
	Fee     uint64       `json:"fee"`
	Ranges  []RangeProof `json:"ranges"`  // one for each output
	Balance Proof        `json:"balance"` // that the amounts add up
}

// context is hashed into every proof of a transfer, so none can be moved to
// another one.
func (tx *Transfer) context(memo string) string {
	t := transcript.New("data_structures/transfer")
	t.Append("memo", []byte(memo))
	t.Append("fee", new(big.Int).SetUint64(tx.Fee).Bytes())
	t.Append("inputs", []byte{byte(len(tx.Inputs))})
	appendInts(t, "input", tx.Inputs...)
	appendInts(t, "output", tx.Outputs...)
	return string(t.Challenge("context", 32))
}

// excess is inputs / (outputs * g^fee). If the amounts balance, the g parts
// cancel and what is left is a power of h, whose exponent the spender knows.
func (tx *Transfer) excess() *big.Int {
	out := exp(g, new(big.Int).SetUint64(tx.Fee))
	for _, c := range tx.Outputs {
		out = mul(out, c)
	}
	in := big.NewInt(1)
	for _, c := range tx.Inputs {
		in = mul(in, c)
	}
	return div(in, out)
}

// NewTransfer spends the inputs into outputs of the given amounts, and returns
// the openings of the outputs, which their owners need to spend them.
func NewTransfer(memo string, inputs []Opening, amounts []uint64, fee uint64) (_ *Transfer, _ []Opening, err error) {
	_, end := transfers.Trace(context.Background())
	defer end(&err)
	if len(inputs) < 1 || len(inputs) > MaxParts || len(amounts) < 1 || len(amounts) > MaxParts {
		return nil, nil, errors.New("sigma: too many or too few inputs or outputs")
	}
	tx := &Transfer{Fee: fee}
	var in, out uint64
	blinding := new(big.Int)
	for _, o := range inputs {
		if o.Value >= 1<<AmountBits {
			return nil, nil, errors.New("sigma: amount too large")
		}
		in += o.Value
		blinding.Add(blinding, o.Blinding)
		tx.Inputs = append(tx.Inputs, o.Commitment())
	}
	var outputs []Opening
	for _, amount := range amounts {
		if amount >= 1<<AmountBits {
			return nil, nil, errors.New("sigma: amount too large")
		}
		out += amount
		c, o := Commit(amount)
		blinding.Sub(blinding, o.Blinding)
		tx.Outputs, outputs = append(tx.Outputs, c), append(outputs, o)
	}
	if fee > in || in-fee != out {
		return nil, nil, errors.New("sigma: amounts do not balance")
	}
	context := tx.context(memo)
	for _, o := range outputs {
		r, err := ProveRange(context, o, AmountBits)
		if err != nil {
			return nil, nil, err
		}
		tx.Ranges = append(tx.Ranges, r)
	}
	tx.Balance = prove(context, h, tx.excess(), blinding.Mod(blinding, q))
	return tx, outputs, nil
}

// Verify checks the transfer. It does not check that the inputs exist and are
// unspent: that is the ledger's job. Since they are outputs of earlier
// transfers, their ranges were checked then.
func (tx *Transfer) Verify(memo string) (err error) {
	_, end := verifications.Trace(context.Background())
	defer end(&err)
	if len(tx.Inputs) < 1 || len(tx.Inputs) > MaxParts || len(tx.Outputs) < 1 ||
		len(tx.Outputs) > MaxParts || len(tx.Ranges) != len(tx.Outputs) {
		return ErrProof
	}
	for _, c := range append(append([]*big.Int{}, tx.Inputs...), tx.Outputs...) {
		if !isElement(c) {
			return ErrProof
		}
	}
	context := tx.context(memo)
	for i, c := range tx.Outputs {
		if err := VerifyRange(context, c, AmountBits, tx.Ranges[i]); err != nil {
			return err
		}
	}
	return verify(context, h, tx.excess(), tx.Balance)
}

// ANCHOR_END: transfer
