// Command fmindex indexes a file and looks up patterns in the index: how many
// times each occurs and where, with the text around the first few matches read
// back out of the index, not out of the file. With -save the index is written
// to a file, and with -load it is read back, so that the file itself is no
// longer needed.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/muratcanozdemir/data_structures/capstone/disk"
	"github.com/muratcanozdemir/data_structures/capstone/fmindex"
	"github.com/muratcanozdemir/data_structures/capstone/record"
	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
)

func main() {
	defer telemetry.Report()
	rate := flag.Int("rate", fmindex.DefaultSampleRate, "remember one text position in this many")
	context := flag.Int("context", 20, "bytes shown on each side of a match")
	show := flag.Int("show", 5, "matches shown for each pattern")
	save := flag.String("save", "", "write the index to this file")
	load := flag.String("load", "", "read the index from this file instead of indexing one")
	flag.Parse()
	if err := run(flag.Args(), *rate, *context, *show, *save, *load, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "fmindex:", err)
		os.Exit(1)
	}
}

func run(args []string, rate, context, show int, save, load string, out io.Writer) error {
	var x *fmindex.Index
	if load != "" {
		data, err := record.ReadSealedOn(disk.OS, load)
		if err != nil {
			return err
		}
		if x, err = fmindex.Unmarshal(data); err != nil {
			return err
		}
	} else {
		if len(args) == 0 {
			return fmt.Errorf("usage: fmindex [flags] file pattern, or fmindex -load index pattern")
		}
		text, err := os.ReadFile(args[0])
		if err != nil {
			return err
		}
		args = args[1:]
		x = fmindex.Build(text, rate)
		fmt.Fprintf(out, "indexed %d bytes in %d bytes (%.2fx)\n", x.Len(), x.Bytes(), float64(x.Bytes())/float64(max(1, x.Len())))
	}
	if save != "" {
		data, err := x.Marshal()
		if err != nil {
			return err
		}
		if err := record.RemoveTemporaries(disk.OS, save); err != nil {
			return err
		}
		if err := record.WriteSealedOn(disk.OS, save, data); err != nil {
			return err
		}
	}
	for _, p := range args {
		at := x.Locate([]byte(p))
		fmt.Fprintf(out, "%q: %d\n", p, len(at))
		for _, i := range at[:min(show, len(at))] {
			lo, hi := max(0, i-context), min(x.Len(), i+len(p)+context)
			fmt.Fprintf(out, "  %d: %q\n", i, x.Extract(lo, hi))
		}
	}
	return nil
}
