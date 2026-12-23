package raft

import (
	"strings"
	"testing"
)

// sent counts the messages of one kind that are waiting to go to a peer, and
// the commands in them.
func sent(messages []Message, to string, kind MessageType) (count, size int) {
	for _, m := range messages {
		if m.To == to && m.Type == kind && (kind != AppendRequest || len(m.Entries) > 0) {
			count++
			for _, e := range m.Entries {
				size += len(e.Command)
			}
		}
	}
	return count, size
}

// A follower far behind is brought up to date in pieces no larger than
// maxBatchBytes, however many large entries it is missing.
func TestLargeEntriesAreSentInPieces(t *testing.T) {
	c := newCluster(t, 3, 1)
	leader := c.elect(0)
	var behind string
	for _, id := range c.ids {
		if c.peers[id] != leader {
			behind = id
		}
	}
	c.peers[behind].down = true
	command := strings.Repeat("x", maxBatchBytes/4)
	for range 20 {
		leader.node.Propose([]byte(command))
		c.run(1)
	}
	c.peers[behind].down = false
	for range 100 {
		c.step()
		for _, m := range c.queue {
			if _, size := sent([]Message{m}, m.To, AppendRequest); size > maxBatchBytes {
				t.Fatalf("one message carries %d bytes of commands", size)
			}
		}
	}
	if got := len(c.peers[behind].applied); got != 20 {
		t.Fatalf("the follower applied %d of 20 commands", got)
	}
}

// What is large is not sent again with every heartbeat and proposal while it is
// still on its way, but is once long enough has passed for it to have been lost.
func TestNotSentAgainWhileInFlight(t *testing.T) {
	for _, test := range []struct {
		name    string
		kind    MessageType
		prepare func(*Node)
	}{
		{"batch", AppendRequest, func(*Node) {}},
		{"snapshot", SnapshotRequest, func(n *Node) {
			n.Committed()
			if err := n.Compact(n.commit, []byte("state")); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			n, err := New(Config{ID: "a", Peers: []string{"b", "c"}, Storage: &MemoryStorage{}})
			if err != nil {
				t.Fatal(err)
			}
			n.campaign()
			n.Step(Message{Type: VoteResponse, From: "b", Term: n.Term()})
			command := []byte(strings.Repeat("x", maxBatchBytes))
			for range 3 {
				index, _, ok := n.Propose(command)
				if !ok {
					t.Fatal("not leader")
				}
				n.Step(Message{Type: AppendResponse, From: "b", Term: n.Term(), Index: index})
			}
			test.prepare(n)
			n.Messages()
			// c has answered nothing: tell the leader where it is.
			n.Step(Message{Type: AppendResponse, From: "c", Term: n.Term(), Reject: true, Index: 1})
			if count, _ := sent(n.Messages(), "c", test.kind); count != 1 {
				t.Fatalf("sent %d times at first", count)
			}
			again := 0
			for range n.config.ElectionTicks - 1 {
				n.Step(Message{Type: AppendResponse, From: "b", Term: n.Term(), Index: n.LastIndex()})
				n.Tick()
				count, _ := sent(n.Messages(), "c", test.kind)
				again += count
			}
			if again != 0 {
				t.Fatalf("sent %d more times while in flight", again)
			}
			for range n.config.HeartbeatTicks + 1 {
				n.Step(Message{Type: AppendResponse, From: "b", Term: n.Term(), Index: n.LastIndex()})
				n.Tick()
				count, _ := sent(n.Messages(), "c", test.kind)
				again += count
			}
			if again != 1 {
				t.Fatalf("sent %d times after the wait", again)
			}
		})
	}
}
