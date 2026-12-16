package sqldb

import "testing"

// Whatever the text, the parsers return a statement or an error. They do not
// panic.
func FuzzParse(f *testing.F) {
	for _, seed := range []string{
		"CREATE TABLE t (a INT, b TEXT, PRIMARY KEY (a))",
		"INSERT INTO t VALUES (1, 'x')",
		"SELECT a, count(*) FROM t WHERE a >= 1 AND b = 'x' GROUP BY a ORDER BY a DESC LIMIT 3",
		"SELECT * FROM t JOIN u ON t.a = u.a",
		"UPDATE t SET b = 'y' WHERE a = 1",
		"DELETE FROM t",
		"'unterminated", "", "SELECT",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, input string) {
		parse(input)
		ParseSelect(input)
	})
}
