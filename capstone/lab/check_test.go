package lab

import "testing"

// A checker that accepts everything would pass every system, so it is tested on
// histories whose answers are known.
func TestChecker(t *testing.T) {
	t.Parallel()
	write := func(v string, call, ret int64) Op { return Op{Input: Write{v}, Call: call, Return: ret} }
	read := func(v string, call, ret int64) Op { return Op{Input: Read{}, Output: v, Call: call, Return: ret} }
	lost := func(v string, call int64) Op { return Op{Input: Write{v}, Call: call, Unknown: true} }
	append_ := func(v string, offset int, call, ret int64) Op {
		return Op{Input: Append{v}, Output: offset, Call: call, Return: ret}
	}
	grant := func(owner string, token uint64, call int64) Op {
		return Op{Input: Acquire{Owner: owner}, Output: Grant{OK: true, Holder: owner, Token: token}, Call: call, Return: call + 1}
	}
	release := func(owner string, token uint64, call int64) Op {
		return Op{Input: Release{owner, token}, Output: Grant{OK: true}, Call: call, Return: call + 1}
	}
	transfer := func(from, to, sawFrom, sawTo int, call int64) Op {
		return Op{Input: Transfer{from, to, sawFrom, sawTo}, Call: call, Return: call + 1}
	}
	audit := func(balances string, call int64) Op {
		return Op{Input: Audit{}, Output: balances, Call: call, Return: call + 1}
	}
	for _, test := range []struct {
		name  string
		model Model
		ok    bool
		ops   []Op
	}{
		{"read after write", Register, true, []Op{write("a", 1, 2), read("a", 3, 4)}},
		{"stale read", Register, false, []Op{write("a", 1, 2), write("b", 3, 4), read("a", 5, 6)}},
		{"read during write sees either", Register, true, []Op{write("a", 1, 2), write("b", 3, 8), read("a", 4, 5), read("b", 6, 7)}},
		{"value cannot go back", Register, false, []Op{write("a", 1, 2), write("b", 3, 9), read("b", 4, 5), read("a", 6, 7)}},
		{"lost write lands late", Register, true, []Op{lost("a", 1), read("", 2, 3), read("a", 4, 5)}},
		{"lost write cannot be undone", Register, false, []Op{lost("a", 1), read("a", 2, 3), read("", 4, 5)}},
		{"lost write never lands", Register, true, []Op{lost("a", 1), read("", 2, 3)}},
		{"two appends at one offset", Log, false, []Op{append_("a", 0, 1, 2), append_("b", 0, 3, 4)}},
		{"appends in turn", Log, true, []Op{append_("a", 0, 1, 2), append_("b", 1, 3, 4)}},
		{"two holders", Lock, false, []Op{grant("x", 1, 1), grant("y", 2, 3)}},
		{"handover", Lock, true, []Op{grant("x", 1, 1), release("x", 1, 3), grant("y", 2, 5)}},
		{"token goes backwards", Lock, false, []Op{grant("x", 5, 1), release("x", 5, 3), grant("y", 4, 5)}},
		{"transfer then audit", Bank, true, []Op{transfer(0, 1, 100, 100, 1), audit("99 101 100 100", 3)}},
		{"half a transfer", Bank, false, []Op{transfer(0, 1, 100, 100, 1), audit("99 100 100 100", 3)}},
		{"lost update", Bank, false, []Op{transfer(0, 1, 100, 100, 1), transfer(0, 2, 100, 100, 3)}},
	} {
		if _, ok := Check(test.model, test.ops); ok != test.ok {
			t.Errorf("%s: linearizable = %v", test.name, ok)
		}
	}
}
