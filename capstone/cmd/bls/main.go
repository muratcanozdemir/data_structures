// Command bls shows what a pairing gives: a signature, many signatures added
// into one, a key that nobody holds and any three of five sign for, and the
// attack that adding up invites.
package main

import (
	"flag"
	"fmt"
	"io"
	"math/big"
	"os"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/bls"
	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
)

func main() {
	defer telemetry.Report()
	holders := flag.Int("n", 5, "holders of the shared key")
	threshold := flag.Int("t", 2, "holders that cannot sign; one more can")
	flag.Parse()
	if err := command(*threshold, *holders, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "bls:", err)
		os.Exit(1)
	}
}

func verdict(err error) string {
	if err != nil {
		return "refused"
	}
	return "verifies"
}

func command(t, n int, w io.Writer) error {
	// A shared key: everyone deals, and the second holder cheats one of them.
	var deals []bls.Deal
	for i := range n {
		d, err := bls.NewDeal(t, n)
		if err != nil {
			return err
		}
		if i == 1 {
			d.Shares[0] = big.NewInt(1)
		}
		deals = append(deals, d)
	}
	group, shares, rejected, err := bls.Generate(t, deals)
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "a key shared by %d, needing %d; thrown out: the deals of %v\n", n, t+1, rejected)

	message := []byte("release the funds")
	start := time.Now()
	for _, who := range [][]bls.Share{shares[:t+1], shares[n-t-1:], shares[:t]} {
		var parts []bls.Partial
		var ids []int
		for _, s := range who {
			parts, ids = append(parts, s.Sign(message)), append(ids, s.ID)
		}
		sig, err := group.Combine(message, parts)
		if err != nil {
			fmt.Fprintf(w, "  holders %v: %v\n", ids, err)
			continue
		}
		fmt.Fprintf(w, "  holders %v: a signature that %s\n", ids, verdict(bls.Verify(group.Key, message, sig)))
	}
	fmt.Fprintf(w, "  (in %v)\n", time.Since(start).Round(time.Millisecond))

	fmt.Fprintln(w, "three signatures on three messages, added into one:")
	var pks []bls.PublicKey
	var messages [][]byte
	var sigs []bls.Signature
	for _, m := range []string{"block 1", "block 2", "block 3"} {
		sk, pk := bls.NewKey()
		pks, messages = append(pks, pk), append(messages, []byte(m))
		sigs = append(sigs, sk.Sign([]byte(m)))
	}
	sum := bls.Aggregate(sigs...)
	fmt.Fprintf(w, "  with all three messages it %s\n", verdict(bls.VerifyAggregate(pks, messages, sum)))
	messages[2] = []byte("block 4")
	fmt.Fprintf(w, "  with one changed it is %s\n", verdict(bls.VerifyAggregate(pks, messages, sum)))
	return nil
}
