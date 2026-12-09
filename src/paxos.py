"""Single-decree Paxos: a group of acceptors agrees on one value."""

import random
import threading
import time
from dataclasses import dataclass


@dataclass(frozen=True)
class Proposal:
    number: tuple  # (round, proposer_id): ordered, and unique per proposer
    value: object


@dataclass(frozen=True)
class Reply:
    ok: bool
    promised: tuple  # highest number the acceptor has promised
    accepted: Proposal = None


class PaxosNode:
    """An acceptor. Set `available` to False to simulate a crashed node."""

    def __init__(self, node_id):
        self.node_id = node_id
        self.available = True
        self.promised = (0, 0)
        self.accepted = None
        self._lock = threading.Lock()

    def prepare(self, number):
        """Phase 1. Return None if the node is unreachable."""
        if not self.available:
            return None
        with self._lock:
            if number <= self.promised:
                return Reply(False, self.promised)
            self.promised = number
            return Reply(True, self.promised, self.accepted)

    def accept(self, proposal):
        """Phase 2. Return None if the node is unreachable."""
        if not self.available:
            return None
        with self._lock:
            if proposal.number < self.promised:
                return Reply(False, self.promised)
            self.promised = proposal.number
            self.accepted = proposal
            return Reply(True, self.promised, proposal)


class ConsensusError(Exception):
    """No majority was reached within the allowed number of attempts."""


class PaxosProposer:
    def __init__(self, proposer_id, nodes, backoff=0.01):
        """`proposer_id` must be a positive integer, unique among proposers."""
        self.proposer_id = proposer_id
        self.nodes = list(nodes)
        self.backoff = backoff
        self.round = 0

    @property
    def quorum(self):
        return len(self.nodes) // 2 + 1

    def propose_value(self, value, max_attempts=20):
        """Return the chosen value, which may be one proposed earlier by another."""
        for attempt in range(max_attempts):
            self.round += 1
            number = (self.round, self.proposer_id)

            # Phase 1: collect promises from a majority.
            replies = self._reachable(node.prepare(number) for node in self.nodes)
            promises = [r for r in replies if r.ok]
            if len(promises) >= self.quorum:
                # We must adopt the value of the highest proposal already accepted.
                accepted = [r.accepted for r in promises if r.accepted is not None]
                chosen = (
                    max(accepted, key=lambda p: p.number).value if accepted else value
                )

                # Phase 2: ask the acceptors to accept it.
                proposal = Proposal(number, chosen)
                replies = self._reachable(node.accept(proposal) for node in self.nodes)
                if sum(r.ok for r in replies) >= self.quorum:
                    return chosen

            # Skip past any higher round, then back off so duelling proposers
            # do not keep pre-empting each other.
            self.round = max([self.round] + [r.promised[0] for r in replies])
            time.sleep(random.uniform(0, self.backoff * min(attempt + 1, 10)))

        raise ConsensusError(f"no consensus after {max_attempts} attempts")

    @staticmethod
    def _reachable(replies):
        return [reply for reply in replies if reply is not None]
