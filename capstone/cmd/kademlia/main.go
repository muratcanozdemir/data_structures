// Command kademlia runs the Kademlia distributed hash table through three jobs
// and prints what each cost: how little of a network a node knows and how many
// rounds a lookup takes as the network grows, whether values survive the
// replacement of every node with and without being republished, and what size of
// k, which is both the copies of a value and the size of a bucket, it takes to
// survive half the nodes leaving at once.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"strconv"

	"github.com/muratcanozdemir/data_structures/capstone/kademlia"
	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
)

func main() {
	defer telemetry.Report()
	n := flag.Int("n", 1600, "nodes in the largest network")
	values := flag.Int("values", 100, "values stored")
	seed := flag.Uint64("seed", 1, "seed for the network")
	flag.Parse()
	if err := run(*n, *values, *seed, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "kademlia:", err)
		os.Exit(1)
	}
}

func network(cfg kademlia.Config, size, values int) (*kademlia.Cluster, error) {
	c, err := kademlia.New(cfg)
	if err != nil {
		return nil, err
	}
	for range size {
		c.Add()
	}
	for i := range values {
		if _, err := c.Put(0, "v"+strconv.Itoa(i), []byte("x")); err != nil {
			return nil, err
		}
	}
	return c, nil
}

func readable(c *kademlia.Cluster, values int, rng *rand.Rand) (int, error) {
	live, read := c.Live(), 0
	for i := range values {
		f, err := c.Get(live[rng.IntN(len(live))], "v"+strconv.Itoa(i))
		if err != nil {
			return 0, err
		}
		if f.OK {
			read++
		}
	}
	return read, nil
}

func run(n, values int, seed uint64, w io.Writer) error {
	if n < 64 || values < 1 {
		return errors.New("need at least 64 nodes and 1 value")
	}
	rng := rand.New(rand.NewPCG(seed, 2))

	fmt.Fprintln(w, "size: 200 lookups in each, 8 contacts to a bucket")
	fmt.Fprintf(w, "  %8s %18s %8s %10s\n", "nodes", "contacts per node", "hops", "requests")
	for _, size := range []int{n / 16, n / 4, n} {
		c, err := network(kademlia.Config{Seed: seed}, size, 0)
		if err != nil {
			return err
		}
		contacts, hops, requests := 0, 0, 0
		for i := range size {
			contacts += c.Contacts(i)
		}
		for i := range 200 {
			f, err := c.FindNode(rng.IntN(size), kademlia.Key("t"+strconv.Itoa(i)))
			if err != nil {
				return err
			}
			hops, requests = hops+f.Hops, requests+f.Queries
		}
		fmt.Fprintf(w, "  %8d %18.1f %8.1f %10.1f\n", size, float64(contacts)/float64(size), float64(hops)/200, float64(requests)/200)
	}

	size := n / 16
	fmt.Fprintf(w, "churn: %d nodes, every one but the publisher replaced, one at a time\n", size)
	for _, republish := range []int{2000, -1} {
		// The publisher's own renewal is put off, to see what the holders do.
		c, err := network(kademlia.Config{Seed: seed, Expire: 1 << 30, Republish: republish, Refresh: 2000}, size, values)
		if err != nil {
			return err
		}
		for old := 1; old < size; old++ {
			c.Leave(old)
			c.Add()
			c.Run(500)
		}
		read, err := readable(c, values, rng)
		if err != nil {
			return err
		}
		how := "holders republish"
		if republish < 0 {
			how = "nobody republishes"
		}
		fmt.Fprintf(w, "  %-20s %d of %d values readable\n", how+":", read, values)
	}

	fmt.Fprintf(w, "loss: %d nodes, half of them leave at once\n", n/4)
	for _, k := range []int{1, 2, 4, 8} {
		c, err := network(kademlia.Config{Seed: seed, K: k}, n/4, values)
		if err != nil {
			return err
		}
		// The publisher goes too.
		for i, j := range rng.Perm(n / 4) {
			if i < n/8 {
				c.Leave(j)
			}
		}
		read, err := readable(c, values, rng)
		if err != nil {
			return err
		}
		fmt.Fprintf(w, "  k=%d: %d of %d values readable\n", k, read, values)
	}
	return nil
}
