import unittest

from count_min_sketch import CountMinSketch
from crdt import ORSet, PNCounter
from gossip import GossipCluster
from hyperloglog import HyperLogLog
from merkle_tree import MerkleTree
from vector_clock import VectorClock


class SketchTest(unittest.TestCase):
    def test_count_min_never_undercounts(self):
        left, right = CountMinSketch(50, 4), CountMinSketch(50, 4)
        for i in range(500):
            (left if i % 2 else right).add(f"k{i % 100}")
        left.merge(right)
        self.assertTrue(all(left.estimate(f"k{i}") >= 5 for i in range(100)))
        self.assertRaises(ValueError, left.merge, CountMinSketch(10, 4))

    def test_hyperloglog_error_and_merge(self):
        for n in (0, 100, 50_000):
            left, right = HyperLogLog(), HyperLogLog()
            for i in range(n):
                (left if i % 2 else right).add(str(i))
                left.add(str(i // 2))  # duplicates and overlap change nothing
            left.merge(right)
            self.assertLessEqual(abs(left.count() - n), 0.05 * n)


class ReplicationTest(unittest.TestCase):
    def test_vector_clocks(self):
        a = VectorClock().tick("a")
        b = a.tick("b")
        c = a.tick("c")
        self.assertEqual(a.compare(b), "before")
        self.assertEqual(b.compare(a), "after")
        self.assertEqual(b.compare(c), "concurrent")
        self.assertEqual(b.merge(c).compare(c), "after")
        self.assertEqual(a.compare(a), "equal")

    def test_counter_converges(self):
        a, b = PNCounter("a"), PNCounter("b")
        a.increment(5)
        b.decrement(2)
        a.merge(b)
        b.merge(a)
        a.merge(b)  # merging again changes nothing
        self.assertEqual((a.value, b.value), (3, 3))

    def test_concurrent_add_beats_remove(self):
        a, b = ORSet(), ORSet()
        a.add("x")
        b.merge(a)
        a.remove("x")
        b.add("x")
        a.merge(b)
        b.merge(a)
        self.assertEqual((a.value, b.value), ({"x"}, {"x"}))

    def test_gossip_converges(self):
        cluster = GossipCluster(50, seed=3)
        cluster.nodes[0].set("k", "old")
        cluster.nodes[7].set("k", "other")
        cluster.nodes[9].set("j", 1)
        self.assertLess(cluster.run_until_converged(), 15)
        self.assertEqual(cluster.nodes[30].get("k"), "other")


class MerkleTest(unittest.TestCase):
    def test_proofs_and_diff(self):
        for n in (1, 2, 5, 8, 13):
            blocks = [str(i).encode() for i in range(n)]
            tree = MerkleTree(blocks)
            for i, block in enumerate(blocks):
                self.assertTrue(MerkleTree.verify(block, tree.proof(i), tree.root))
                self.assertFalse(MerkleTree.verify(b"bad", tree.proof(i), tree.root))
            changed = list(blocks)
            changed[n // 2] = b"changed"
            changed[-1] = b"changed too"
            self.assertEqual(tree.diff(MerkleTree(changed)), sorted({n // 2, n - 1}))
            self.assertEqual(tree.diff(tree), [])
