"""Gossip: spread updates by repeatedly syncing with random peers (simulated)."""

import random


class GossipNode:
    def __init__(self, name):
        self.name = name
        self.state = {}  # key -> (version, writer, value)

    def set(self, key, value):
        version = self.state.get(key, (0, "", None))[0] + 1
        self.state[key] = (version, self.name, value)

    def get(self, key, default=None):
        return self.state[key][2] if key in self.state else default

    def sync(self, peer):
        """Push-pull: afterwards both hold the newer entry for every key."""
        for key in self.state.keys() | peer.state.keys():
            entries = [n.state[key] for n in (self, peer) if key in n.state]
            # Higher version wins; concurrent writes are settled by writer name.
            newest = max(entries, key=lambda e: e[:2])
            self.state[key] = peer.state[key] = newest


class GossipCluster:
    def __init__(self, size, fanout=1, seed=None):
        self._random = random.Random(seed)
        self.fanout = fanout
        self.nodes = [GossipNode(f"node-{i}") for i in range(size)]

    def round(self):
        """Every node syncs with `fanout` random peers."""
        for node in self.nodes:
            peers = [p for p in self.nodes if p is not node]
            for peer in self._random.sample(peers, min(self.fanout, len(peers))):
                node.sync(peer)

    def converged(self):
        return all(n.state == self.nodes[0].state for n in self.nodes)

    def run_until_converged(self, max_rounds=1000):
        """Return the number of rounds taken."""
        for rounds in range(max_rounds + 1):
            if self.converged():
                return rounds
            self.round()
        raise RuntimeError("did not converge")
