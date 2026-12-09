import threading
import unittest

from paxos import ConsensusError, PaxosNode, PaxosProposer, Proposal
from raft import Cluster


class PaxosTest(unittest.TestCase):
    def setUp(self):
        self.nodes = [PaxosNode(i) for i in range(5)]

    def proposer(self, i):
        return PaxosProposer(i, self.nodes, backoff=0.001)

    def test_chosen_value_never_changes(self):
        self.assertEqual(self.proposer(1).propose_value("first"), "first")
        self.assertEqual(self.proposer(2).propose_value("second"), "first")

    def test_concurrent_proposers_agree(self):
        results = []
        threads = [
            threading.Thread(target=lambda i=i: results.append(
                self.proposer(i).propose_value(f"v{i}", max_attempts=200)))
            for i in range(1, 6)
        ]
        for thread in threads:
            thread.start()
        for thread in threads:
            thread.join()
        self.assertEqual(len(results), 5)
        self.assertEqual(len(set(results)), 1)

    def test_needs_a_majority(self):
        for node in self.nodes[:2]:
            node.available = False
        self.assertEqual(self.proposer(1).propose_value("ok"), "ok")
        self.nodes[2].available = False
        with self.assertRaises(ConsensusError):
            self.proposer(2).propose_value("no", max_attempts=2)

    def test_accept_raises_the_promise(self):
        node = self.nodes[0]
        node.accept(Proposal((5, 1), "v"))
        self.assertFalse(node.prepare((4, 2)).ok)


class RaftTest(unittest.TestCase):
    def test_elects_one_leader_and_replicates(self):
        for seed in range(30):
            cluster = Cluster(5, seed)
            leader = cluster.run_until_leader()
            leader.propose("a")
            leader.propose("b")
            cluster.run(10)
            self.assertEqual(sum(n.state == "leader" for n in cluster.nodes), 1)
            for node in cluster.nodes:
                self.assertEqual(node.applied, ["a", "b"])

    def test_partition_and_recovery(self):
        for seed in range(30):
            cluster = Cluster(5, seed)
            old = cluster.run_until_leader()
            others = [n.node_id for n in cluster.nodes if n is not old]
            minority, majority = [old.node_id, others[0]], others[1:]
            cluster.partition(minority, majority)

            old.propose("lost")
            new = cluster.run_until_leader(among=majority)
            new.propose("kept")
            cluster.run(10)
            self.assertNotIn("lost", old.applied)

            cluster.heal()
            cluster.run(100)
            for node in cluster.nodes:
                self.assertEqual(node.applied, ["kept"])
                self.assertEqual(node.log, cluster.leader().log)

    def test_random_partitions_never_diverge(self):
        import random
        for seed in range(100):
            rng = random.Random(seed)
            cluster = Cluster(5, seed)
            for step in range(60):
                ids = rng.sample(range(5), 5)
                cut = rng.randint(0, 5)
                cluster.partition(ids[:cut], ids[cut:])
                cluster.run(rng.randint(1, 30))
                leader = cluster.leader()
                if leader:
                    leader.propose(step)
                logs = sorted((n.applied for n in cluster.nodes), key=len)
                for shorter, longer in zip(logs, logs[1:]):
                    self.assertEqual(longer[:len(shorter)], shorter, f"seed {seed}")

    def test_single_node(self):
        cluster = Cluster(1)
        cluster.run_until_leader().propose("x")
        self.assertEqual(cluster.nodes[0].applied, ["x"])

    def test_only_leader_accepts_commands(self):
        self.assertIsNone(Cluster(3).nodes[0].propose("x"))
