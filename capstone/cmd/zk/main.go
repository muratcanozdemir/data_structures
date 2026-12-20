// Command zk shows the proofs at work: owning a key, moving hidden amounts, and
// proving a long computation without revealing where it started.
package main

import (
	"encoding/json"
	"fmt"
	"log"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/sigma"
	"github.com/muratcanozdemir/data_structures/capstone/stark"
	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
)

func main() {
	defer telemetry.Report()
	if err := keys(); err != nil {
		log.Fatal(err)
	}
	if err := transfer(); err != nil {
		log.Fatal(err)
	}
	if err := computation(); err != nil {
		log.Fatal(err)
	}
}

func keys() error {
	fmt.Println("Schnorr: I hold the secret key, and here is not the key")
	key := sigma.NewKey()
	proof := key.Prove("log in to bank, session 1")
	if err := sigma.VerifyKey("log in to bank, session 1", key.Public, proof); err != nil {
		return err
	}
	fmt.Println("  accepted for session 1")
	fmt.Println("  replayed for session 2:", sigma.VerifyKey("log in to bank, session 2", key.Public, proof))
	return nil
}

func transfer() error {
	fmt.Println("\nA transfer with hidden amounts: 70 + 30 = 60 + 39 + fee 1")
	_, first := sigma.Commit(70)
	_, second := sigma.Commit(30)
	inputs := []sigma.Opening{first, second}
	start := time.Now()
	tx, _, err := sigma.NewTransfer("demo", inputs, []uint64{60, 39}, 1)
	if err != nil {
		return err
	}
	proving := time.Since(start)
	data, err := json.Marshal(tx)
	if err != nil {
		return err
	}
	start = time.Now()
	if err := tx.Verify("demo"); err != nil {
		return err
	}
	fmt.Printf("  accepted: %d KiB, proven in %v, verified in %v\n",
		len(data)/1024, proving.Round(time.Millisecond), time.Since(start).Round(time.Millisecond))
	tx.Fee = 0
	fmt.Println("  with the fee changed to 0:", tx.Verify("demo"))
	_, _, err = sigma.NewTransfer("demo", inputs, []uint64{100, 1}, 0)
	fmt.Println("  spending 101 out of 100:", err)
	return nil
}

func computation() error {
	fmt.Println("\nSTARK: I know where a chain of x -> x^7+42 started, and it ends here")
	fmt.Printf("  %7s %12s %12s %10s\n", "steps", "prove", "verify", "proof")
	for _, length := range []int{64, 1024, 16384} {
		trace, result := stark.PreimageTrace(123456789, length)
		air := stark.Preimage(length, result)
		start := time.Now()
		proof, err := stark.Prove(air, trace)
		if err != nil {
			return err
		}
		proving := time.Since(start)
		data, err := json.Marshal(proof)
		if err != nil {
			return err
		}
		start = time.Now()
		if err := stark.Verify(air, length, proof); err != nil {
			return err
		}
		fmt.Printf("  %7d %12v %12v %6d KiB\n", length, proving.Round(time.Millisecond),
			time.Since(start).Round(100*time.Microsecond), len(data)/1024)
		if length == 16384 {
			wrong := stark.Preimage(length, result.Add(1))
			fmt.Println("  the same proof for another result:", stark.Verify(wrong, length, proof))
		}
	}
	return nil
}
