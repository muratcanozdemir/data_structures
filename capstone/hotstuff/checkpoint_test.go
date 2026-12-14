package hotstuff

import (
	"fmt"
	"slices"
	"testing"
)

// many commits commands one after another and returns them.
func (c *cluster) many(from, to int) (commands []string) {
	for i := from; i < to; i++ {
		commands = append(commands, fmt.Sprint("c", i))
		c.submit(commands[len(commands)-1])
		c.run(20)
	}
	return commands
}

// held is how many blocks a replica keeps.
func (c *cluster) held(id string) int { return len(c.storage[id].blocks) }

func TestCheckpointsBoundTheLog(t *testing.T) {
	c := newCluster(t, 4)
	want := c.many(0, 10)
	c.run(600) // idle: the leader still proposes, now and then
	c.agree(want...)
	for _, id := range c.ids {
		// What is kept is what came after the last checkpoint.
		if view := c.nodes[id].View(); view < 100 || c.held(id) > 4*int(c.every) {
			t.Errorf("%s keeps %d blocks at view %d", id, c.held(id), view)
		}
	}
	// One that restarts takes up the state and goes on from there.
	c.start("n2")
	c.collect("n2")
	if c.restored["n2"] != 1 {
		t.Fatal("n2 did not restart from its checkpoint")
	}
	want = append(want, c.many(10, 12)...)
	c.run(100)
	c.agree(want...)
}

// One that was away while the blocks it lacks were discarded is given the state.
func TestStateTransfer(t *testing.T) {
	c := newCluster(t, 4)
	want := c.many(0, 3)
	delete(c.nodes, "n2")
	want = append(want, c.many(3, 30)...)
	c.start("n2")
	c.run(600)
	c.agree(want...)
	if c.restored["n2"] == 0 {
		t.Fatal("n2 caught up without the state")
	}
	// What it was given it keeps, and it takes part again.
	c.start("n2")
	c.collect("n2")
	delete(c.nodes, "n3")
	want = append(want, c.many(30, 33)...)
	c.run(600)
	c.agree(want...)
}

// A newcomer, after changes whose blocks are long gone, follows the proof of
// each.
func TestStateTransferAcrossEpochs(t *testing.T) {
	c := newCluster(t, 4)
	c.standby("n5")
	c.standby("n6")
	delete(c.nodes, "n6")
	want := c.many(0, 3)
	c.reconfigure(0, "n1", "n2", "n3", "n5")
	c.run(300)
	want = append(want, c.many(3, 20)...)
	c.reconfigure(1, "n1", "n2", "n5", "n6")
	c.run(300)
	c.start("n6")
	want = append(want, c.many(20, 30)...)
	c.run(900)
	c.inEpoch(2, "n1", "n2", "n5", "n6")
	// A newcomer may propose again what it was told of and never saw run, so
	// repeats are left out, as an application must leave them out.
	for _, id := range []string{"n1", "n2", "n5", "n6"} {
		var once []string
		for _, command := range c.executed[id] {
			if !slices.Contains(once, command) {
				once = append(once, command)
			}
		}
		c.executed[id] = once
	}
	c.executedBy([]string{"n1", "n2", "n5", "n6"}, want...)
	if c.restored["n6"] == 0 {
		t.Fatal("n6 caught up without the state")
	}
	if got := len(c.nodes["n6"].Changes()); got != 2 {
		t.Errorf("n6 knows of %d changes, want 2", got)
	}
	c.start("n6")
	c.collect("n6")
	c.inEpoch(2, "n6")
}

// A checkpoint is taken only on a quorum's word, and only if the state is the
// one they signed.
func TestForgedCheckpoint(t *testing.T) {
	c := newCluster(t, 4)
	c.run(5)
	delete(c.nodes, "n2")
	c.many(0, 30)
	good := c.nodes["n1"].stable
	if good == nil {
		t.Fatal("no checkpoint")
	}
	c.start("n2")
	behind := c.nodes["n2"]
	forge := func(change func(*Checkpoint)) {
		forged := *good
		forged.Signatures = map[string][]byte{}
		for id, s := range good.Signatures {
			forged.Signatures[id] = s
		}
		change(&forged)
		behind.Step(Message{Type: Snapshot, From: "n1", To: "n2", Checkpoint: &forged})
		if _, ok := behind.Restored(); ok {
			t.Error("took up a forged checkpoint")
		}
	}
	forge(func(f *Checkpoint) { f.State = []byte(`["made up"]`) })
	forge(func(f *Checkpoint) { f.Block.Commands = [][]byte{[]byte("made up")} })
	forge(func(f *Checkpoint) {
		for id := range f.Signatures {
			if len(f.Signatures) >= behind.Quorum() {
				delete(f.Signatures, id)
			}
		}
	})
	forge(func(f *Checkpoint) { f.QC.Signatures = nil })
	behind.Step(Message{Type: Snapshot, From: "n1", To: "n2", Checkpoint: good})
	if state, ok := behind.Restored(); !ok || string(state) != string(good.State) {
		t.Error("refused a good one")
	}
}
