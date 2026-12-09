import unittest

from consistent_hashing import ConsistentHashing
from geohash import geohash
from quadtree import Node, Quadtree
from simple_bloom_filter import BloomFilter
from trie import Trie


class BloomFilterTest(unittest.TestCase):
    def test_no_false_negatives(self):
        bloom = BloomFilter(1000)
        items = [f"item-{i}" for i in range(200)]
        for item in items:
            bloom.add(item)
        self.assertTrue(all(item in bloom for item in items))

    def test_empty_and_bad_input(self):
        self.assertNotIn("x", BloomFilter(10))
        self.assertRaises(ValueError, BloomFilter, 0)
        self.assertRaises(ValueError, BloomFilter, 10, [])
        self.assertRaises(TypeError, BloomFilter(10).add, 5)


class TrieTest(unittest.TestCase):
    def test_words_and_prefixes(self):
        trie = Trie()
        self.assertFalse(trie.starts_with(""))
        trie.insert("hello")
        self.assertTrue(trie.search("hello"))
        self.assertFalse(trie.search("hell"))
        self.assertTrue(trie.starts_with("hell"))
        self.assertFalse(trie.starts_with("help"))


class ConsistentHashingTest(unittest.TestCase):
    keys = [f"key-{i}" for i in range(3000)]

    def test_only_keys_of_removed_node_move(self):
        ring = ConsistentHashing(["a", "b", "c"])
        before = {k: ring.get_node(k) for k in self.keys}
        ring.remove_node("b")
        for key, node in before.items():
            if node != "b":
                self.assertEqual(ring.get_node(key), node)
            else:
                self.assertIn(ring.get_node(key), {"a", "c"})

    def test_load_is_spread(self):
        ring = ConsistentHashing(["a", "b", "c"])
        owners = [ring.get_node(k) for k in self.keys]
        for node in "abc":
            self.assertGreater(owners.count(node), 700)

    def test_membership(self):
        ring = ConsistentHashing()
        self.assertIsNone(ring.get_node("x"))
        ring.add_node("a")
        ring.add_node("a")
        ring.remove_node("a")
        self.assertIsNone(ring.get_node("x"))
        self.assertRaises(KeyError, ring.remove_node, "a")


class GeohashTest(unittest.TestCase):
    def test_known_values(self):
        self.assertEqual(geohash(57.64911, 10.40744, 11), "u4pruydqqvj")
        self.assertEqual(geohash(37.4219999, -122.0840575), "9q9hv")
        self.assertEqual(geohash(0, 0, 3), "s00")

    def test_bad_input(self):
        self.assertRaises(ValueError, geohash, 91, 0)
        self.assertRaises(ValueError, geohash, 0, 181)
        self.assertRaises(ValueError, geohash, 0, 0, 0)


class QuadtreeTest(unittest.TestCase):
    def test_query_matches_brute_force(self):
        tree = Quadtree(4, (0, 100), (0, 100))
        points = [(x, y) for x in range(0, 101, 10) for y in range(0, 101, 10)]
        for x, y in points:
            self.assertTrue(tree.insert(Node(x, y)))
        found = sorted((p.x, p.y) for p in tree.query((20, 55), (90, 100)))
        self.assertEqual(
            found, sorted(p for p in points if 20 <= p[0] <= 55 and p[1] >= 90))

    def test_outside_points_are_refused(self):
        tree = Quadtree(1, (0, 10), (0, 10))
        self.assertFalse(tree.insert(Node(11, 5)))
        self.assertEqual(tree.query((-99, 99), (-99, 99)), [])

    def test_duplicates_do_not_recurse_forever(self):
        tree = Quadtree(1, (0, 10), (0, 10))
        for _ in range(50):
            tree.insert(Node(3, 3))
        self.assertEqual(len(tree.query((3, 3), (3, 3))), 50)
