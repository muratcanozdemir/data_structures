import random
import unittest
from collections import OrderedDict

from graph import CycleError, dijkstra, shortest_path, topological_sort
from heap import MinHeap
from lru_cache import LRUCache
from skip_list import SkipList
from union_find import UnionFind


class LruTest(unittest.TestCase):
    def test_matches_ordered_dict(self):
        rng = random.Random(0)
        cache, model = LRUCache(5), OrderedDict()
        for step in range(2000):
            key = rng.randrange(12)
            if rng.random() < 0.5:
                if key in model:
                    model.move_to_end(key)
                self.assertEqual(cache.get(key), model.get(key))
            else:
                cache.put(key, step)
                model[key] = step
                model.move_to_end(key)
                if len(model) > 5:
                    model.popitem(last=False)
            self.assertEqual(len(cache), len(model))


class HeapTest(unittest.TestCase):
    def test_pops_in_order(self):
        rng = random.Random(0)
        items = [rng.randrange(100) for _ in range(500)]
        heap = MinHeap(items[:250])
        for item in items[250:]:
            heap.push(item)
        self.assertEqual([heap.pop() for _ in items], sorted(items))
        self.assertRaises(IndexError, heap.pop)
        self.assertRaises(IndexError, heap.peek)


class SkipListTest(unittest.TestCase):
    def test_matches_a_dict(self):
        rng = random.Random(0)
        skips, model = SkipList(seed=1), {}
        for step in range(3000):
            key = rng.randrange(200)
            if rng.random() < 0.4:
                self.assertEqual(skips.delete(key), model.pop(key, None) is not None)
            else:
                skips.insert(key, step)
                model[key] = step
        self.assertEqual(list(skips), sorted(model.items()))
        self.assertEqual(len(skips), len(model))


class UnionFindTest(unittest.TestCase):
    def test_union(self):
        sets = UnionFind(range(5))
        self.assertTrue(sets.union(0, 1))
        self.assertTrue(sets.union(1, 2))
        self.assertFalse(sets.union(0, 2))
        self.assertTrue(sets.connected(0, 2))
        self.assertFalse(sets.connected(0, 3))
        self.assertEqual(sets.count, 3)


class GraphTest(unittest.TestCase):
    def test_topological_sort(self):
        graph = {"a": ["b", "c"], "b": ["d"], "c": ["d"]}
        order = topological_sort(graph)
        for node, successors in graph.items():
            for successor in successors:
                self.assertLess(order.index(node), order.index(successor))
        self.assertRaises(CycleError, topological_sort, {1: [2], 2: [1]})

    def test_dijkstra(self):
        graph = {"a": {"b": 4, "c": 1}, "c": {"b": 2}, "b": {"d": 1}, "x": {}}
        self.assertEqual(dijkstra(graph, "a")[0], {"a": 0, "c": 1, "b": 3, "d": 4})
        self.assertEqual(shortest_path(graph, "a", "d"), ["a", "c", "b", "d"])
        self.assertIsNone(shortest_path(graph, "a", "x"))
        self.assertRaises(ValueError, dijkstra, {"a": {"b": -1}}, "a")
