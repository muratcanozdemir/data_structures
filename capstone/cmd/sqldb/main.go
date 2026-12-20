// Command sqldb is an interactive shell for the database. Each line is one
// statement; BEGIN [SERIALIZABLE], COMMIT and ROLLBACK group several.
package main

import (
	"bufio"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"strings"

	"github.com/muratcanozdemir/data_structures/capstone/sqldb"
	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
)

func main() {
	defer telemetry.Report()
	dir := flag.String("data", "data/sqldb", "database directory")
	flag.Parse()
	db, err := sqldb.Open(*dir)
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()
	if err := shell(db, os.Stdin, os.Stdout); err != nil {
		log.Print(err)
	}
}

func shell(db *sqldb.DB, in io.Reader, out io.Writer) error {
	var open *sqldb.Txn
	lines := bufio.NewScanner(in)
	for lines.Scan() {
		line := strings.TrimSpace(lines.Text())
		word := strings.ToUpper(strings.TrimSuffix(line, ";"))
		var err error
		switch {
		case line == "" || strings.HasPrefix(line, "--"):
			continue
		case word == "BEGIN" || word == "BEGIN SERIALIZABLE":
			if open != nil {
				err = fmt.Errorf("already in a transaction")
			} else {
				open = db.Begin(word != "BEGIN")
			}
		case word == "COMMIT" || word == "ROLLBACK":
			if open == nil {
				err = fmt.Errorf("no transaction")
				break
			}
			if word == "COMMIT" {
				err = open.Commit()
			}
			open.Rollback()
			open = nil
		case word == "CHECKPOINT":
			err = db.Checkpoint()
		default:
			tx := open
			if tx == nil {
				tx = db.Begin(false)
			}
			var result sqldb.Result
			result, err = tx.Exec(line)
			if open == nil {
				if err == nil {
					err = tx.Commit()
				}
				tx.Rollback()
			} else if err != nil { // part of the statement may have been applied
				open.Rollback()
				open = nil
				err = fmt.Errorf("%w (transaction rolled back)", err)
			}
			if err == nil {
				show(out, result)
			}
		}
		if err != nil {
			fmt.Fprintln(out, "error:", err)
		}
	}
	if open != nil {
		open.Rollback()
	}
	return lines.Err()
}

func show(out io.Writer, r sqldb.Result) {
	if r.Columns == nil {
		fmt.Fprintf(out, "ok (%d rows)\n", r.Affected)
		return
	}
	fmt.Fprintln(out, strings.Join(r.Columns, " | "))
	for _, row := range r.Rows {
		cells := make([]string, len(row))
		for i, v := range row {
			cells[i] = fmt.Sprint(v)
		}
		fmt.Fprintln(out, strings.Join(cells, " | "))
	}
}
