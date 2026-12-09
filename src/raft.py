"""Raft consensus as a deterministic, in-memory simulation.

Time is measured in ticks and messages travel through a queue, so every run with
the same seed behaves the same way. Implements leader election, log replication
and the commit rule from the Raft paper. Persistence, snapshots and membership
changes are not implemented.
"""

import random
from collections import deque
from dataclasses import dataclass

FOLLOWER, CANDIDATE, LEADER = "follower", "candidate", "leader"


@dataclass(frozen=True)
class LogEntry:
    term: int
    command: object  # None marks the no-op a new leader appends


@dataclass(frozen=True)
class RequestVote:
    term: int
    candidate_id: int
    last_log_index: int
    last_log_term: int


@dataclass(frozen=True)
class VoteResponse:
    term: int
    voter_id: int
    granted: bool


@dataclass(frozen=True)
class AppendEntries:
    term: int
    leader_id: int
    prev_log_index: int
    prev_log_term: int
    entries: tuple  # empty for a pure heartbeat
    leader_commit: int


@dataclass(frozen=True)
class AppendResponse:
    term: int
    follower_id: int
    success: bool
    match_index: int


class RaftNode:
    """One server. Log indexes start at 1, as in the paper."""

    def __init__(self, node_id, peer_ids, send, rng,
                 election_timeout=(10, 20), heartbeat_interval=3):
        self.node_id = node_id
        self.peer_ids = list(peer_ids)
        self._send = send  # send(destination_id, message)
        self._rng = rng
        self._timeout_range = election_timeout
        self._heartbeat_interval = heartbeat_interval

        self.state = FOLLOWER
        self.term = 0
        self.voted_for = None
        self.log = []
        self.commit_index = 0
        self.last_applied = 0
        self.applied = []  # the "state machine": commands in commit order
        self.votes = set()
        self.next_index = {}
        self.match_index = {}
        self._reset_election_timer()

    # Time

    def tick(self):
        self._ticks_left -= 1
        if self._ticks_left > 0:
            return
        if self.state == LEADER:
            self._broadcast_entries()
        else:
            self._start_election()

    def _reset_election_timer(self):
        # Randomised so that nodes rarely start elections at the same time.
        self._ticks_left = self._rng.randint(*self._timeout_range)

    # Client interface

    def propose(self, command):
        """Append a command if leader and return its log index, else None.

        The command is only durable once commit_index reaches that index.
        """
        if self.state != LEADER:
            return None
        if command is None:
            raise ValueError("None is reserved for the leader's no-op entry")
        self.log.append(LogEntry(self.term, command))
        index = len(self.log)
        self._advance_commit()
        self._broadcast_entries()
        return index

    # Messages

    def receive(self, message):
        if message.term > self.term:
            self._step_down(message.term)
        handler = {
            RequestVote: self._on_request_vote,
            VoteResponse: self._on_vote_response,
            AppendEntries: self._on_append_entries,
            AppendResponse: self._on_append_response,
        }[type(message)]
        handler(message)

    def _step_down(self, term):
        if self.state == LEADER:
            self._reset_election_timer()  # it held the heartbeat interval
        self.state = FOLLOWER
        self.term = term
        self.voted_for = None  # one vote per term

    # Elections

    def _start_election(self):
        self.state = CANDIDATE
        self.term += 1
        self.voted_for = self.node_id
        self.votes = {self.node_id}
        self._reset_election_timer()
        request = RequestVote(self.term, self.node_id, len(self.log),
                              self._term_at(len(self.log)))
        for peer in self.peer_ids:
            self._send(peer, request)
        if self._is_majority(len(self.votes)):
            self._become_leader()

    def _on_request_vote(self, message):
        # Never elect a candidate whose log is behind ours.
        up_to_date = (message.last_log_term, message.last_log_index) >= (
            self._term_at(len(self.log)), len(self.log))
        granted = (message.term == self.term
                   and self.voted_for in (None, message.candidate_id)
                   and up_to_date)
        if granted:
            self.voted_for = message.candidate_id
            self._reset_election_timer()
        self._send(message.candidate_id,
                   VoteResponse(self.term, self.node_id, granted))

    def _on_vote_response(self, message):
        if self.state != CANDIDATE or message.term != self.term or not message.granted:
            return
        self.votes.add(message.voter_id)
        if self._is_majority(len(self.votes)):
            self._become_leader()

    def _become_leader(self):
        self.state = LEADER
        self.next_index = {peer: len(self.log) + 1 for peer in self.peer_ids}
        self.match_index = {peer: 0 for peer in self.peer_ids}
        # Committing an entry from this term also commits everything before it.
        self.log.append(LogEntry(self.term, None))
        self._advance_commit()
        self._broadcast_entries()

    # Replication

    def _broadcast_entries(self):
        self._ticks_left = self._heartbeat_interval
        for peer in self.peer_ids:
            self._send_entries(peer)

    def _send_entries(self, peer):
        prev_index = self.next_index[peer] - 1
        self._send(peer, AppendEntries(
            self.term, self.node_id, prev_index, self._term_at(prev_index),
            tuple(self.log[prev_index:]), self.commit_index))

    def _on_append_entries(self, message):
        if message.term < self.term:
            self._send(message.leader_id,
                       AppendResponse(self.term, self.node_id, False, 0))
            return
        self.state = FOLLOWER  # a leader exists for this term
        self._reset_election_timer()

        prev = message.prev_log_index
        if prev > len(self.log) or self._term_at(prev) != message.prev_log_term:
            self._send(message.leader_id,
                       AppendResponse(self.term, self.node_id, False, 0))
            return

        for index, entry in enumerate(message.entries, start=prev + 1):
            if index <= len(self.log) and self._term_at(index) != entry.term:
                del self.log[index - 1:]  # drop the conflicting suffix
            if index > len(self.log):
                self.log.append(entry)

        match = prev + len(message.entries)
        # Entries past `match` are unverified, so do not commit them yet.
        self.commit_index = max(self.commit_index, min(message.leader_commit, match))
        self._apply()
        self._send(message.leader_id,
                   AppendResponse(self.term, self.node_id, True, match))

    def _on_append_response(self, message):
        if self.state != LEADER or message.term != self.term:
            return
        peer = message.follower_id
        if message.success:
            self.match_index[peer] = max(self.match_index[peer], message.match_index)
            self.next_index[peer] = self.match_index[peer] + 1
            self._advance_commit()
        else:  # logs diverge: step back one entry and retry
            self.next_index[peer] = max(1, self.next_index[peer] - 1)
            self._send_entries(peer)

    def _advance_commit(self):
        for index in range(len(self.log), self.commit_index, -1):
            if self._term_at(index) != self.term:
                break  # older terms are never committed by counting replicas
            replicas = 1 + sum(m >= index for m in self.match_index.values())
            if self._is_majority(replicas):
                self.commit_index = index
                self._apply()
                break

    def _apply(self):
        while self.last_applied < self.commit_index:
            self.last_applied += 1
            command = self.log[self.last_applied - 1].command
            if command is not None:
                self.applied.append(command)

    def _term_at(self, index):
        return self.log[index - 1].term if index else 0

    def _is_majority(self, count):
        return count > (len(self.peer_ids) + 1) // 2


class Cluster:
    """Runs the nodes and carries their messages, with optional partitions."""

    def __init__(self, size=5, seed=0):
        rng = random.Random(seed)
        self._queue = deque()
        self._groups = [set(range(size))]
        self.nodes = [
            RaftNode(i, [p for p in range(size) if p != i], self._sender(i), rng)
            for i in range(size)
        ]

    def _sender(self, source):
        return lambda destination, message: self._queue.append(
            (source, destination, message))

    def partition(self, *groups):
        """Split the network. Nodes left out of every group are isolated."""
        self._groups = [set(group) for group in groups]

    def heal(self):
        self._groups = [set(range(len(self.nodes)))]

    def step(self):
        """Advance one tick and deliver every message that results."""
        for node in self.nodes:
            node.tick()
        while self._queue:
            source, destination, message = self._queue.popleft()
            if any(source in g and destination in g for g in self._groups):
                self.nodes[destination].receive(message)

    def run(self, ticks):
        for _ in range(ticks):
            self.step()

    def leader(self, among=None):
        """The highest-term leader among the given node ids, or None."""
        ids = range(len(self.nodes)) if among is None else among
        leaders = [self.nodes[i] for i in ids if self.nodes[i].state == LEADER]
        return max(leaders, key=lambda n: n.term, default=None)

    def run_until_leader(self, among=None, max_ticks=1000):
        for _ in range(max_ticks):
            leader = self.leader(among)
            if leader is not None:
                return leader
            self.step()
        raise RuntimeError("no leader elected")
