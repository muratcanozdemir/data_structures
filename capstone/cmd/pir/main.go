// Command pir fetches a record from a database without the server learning
// which: first from two servers that do not talk, then from one, under
// homomorphic encryption. It reports what each costs.
package main

import (
	"bytes"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/pir"
	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
)

func main() {
	defer telemetry.Report()
	records := flag.Int("records", 64, "records in the database")
	index := flag.Int("index", 42, "the one to fetch")
	flag.Parse()
	if err := command(*records, *index, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "pir:", err)
		os.Exit(1)
	}
}

const size = 1024

func command(n, index int, w io.Writer) error {
	if n < 1 || n > 4096 {
		return fmt.Errorf("%d records; from 1 to 4096", n)
	}
	records := make([][]byte, n)
	for i := range records {
		records[i] = make([]byte, size)
		copy(records[i], fmt.Sprintf("the contents of record %d", i))
	}
	d, err := pir.NewDatabase(records)
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "%d records of %d bytes, %d in all; fetching number %d\n", n, size, n*size, index)

	start := time.Now()
	a, b, err := pir.XORQueries(n, index)
	if err != nil {
		return err
	}
	x, err := d.XOR(a)
	if err != nil {
		return err
	}
	y, err := d.XOR(b)
	if err != nil {
		return err
	}
	record, err := pir.XORRecover(x, y)
	if err != nil {
		return err
	}
	report(w, "two servers", record, len(a)+len(b), len(x)+len(y), time.Since(start))

	start = time.Now()
	client, err := pir.NewClient(pir.Default, n, size)
	if err != nil {
		return err
	}
	q, err := client.Query(index)
	if err != nil {
		return err
	}
	answer, err := d.Answer(client.Scheme(), q)
	if err != nil {
		return err
	}
	if record, err = client.Recover(answer); err != nil {
		return err
	}
	var up, down int
	for _, ct := range append(q.Rows, q.Cols...) {
		up += client.Scheme().Size(ct)
	}
	for _, ct := range answer {
		down += client.Scheme().Size(ct)
	}
	report(w, "one server, encrypted", record, up, down, time.Since(start))
	return nil
}

func report(w io.Writer, name string, record []byte, up, down int, took time.Duration) {
	fmt.Fprintf(w, "  %-22s got %q\n", name, bytes.TrimRight(record, "\x00"))
	fmt.Fprintf(w, "  %-22s sent %d bytes, received %d, in %v\n", "", up, down, took.Round(10*time.Microsecond))
}
