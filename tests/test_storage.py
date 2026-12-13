import os
import random
import tempfile
import unittest

from bplus_tree import BPlusTree
from lsm_tree import LSMTree
from wal import CorruptLogError, WriteAheadLog


class WalTest(unittest.TestCase):
    def setUp(self):
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        self.path = os.path.join(directory.name, "log")

    def write(self, *records):
        log = WriteAheadLog(self.path)
        for record in records:
            log.append(record)
        log.close()

    def reopen(self):
        log = WriteAheadLog(self.path)
        self.addCleanup(log.close)
        return log

    def test_torn_tail_is_dropped(self):
        self.write(b"one", b"two")
        os.truncate(self.path, os.path.getsize(self.path) - 1)
        log = self.reopen()
        self.assertEqual(log.replay(), [b"one"])
        log.append(b"three")
        self.assertEqual(self.reopen().replay(), [b"one", b"three"])

    def test_zero_tail_is_dropped(self):
        self.write(b"one")
        with open(self.path, "ab") as file:
            file.write(bytes(17))
        log = self.reopen()
        self.assertEqual(log.replay(), [b"one"])
        log.append(b"two")
        self.assertEqual(self.reopen().replay(), [b"one", b"two"])

    def test_empty_record_is_refused(self):
        self.assertRaises(ValueError, self.reopen().append, b"")

    def test_damage_in_the_middle_is_reported(self):
        self.write(b"one", b"two")
        with open(self.path, "r+b") as file:
            file.seek(8)
            file.write(b"X")
        self.assertRaises(CorruptLogError, WriteAheadLog, self.path)


class LsmTest(unittest.TestCase):
    def test_matches_a_dict_across_restarts(self):
        rng = random.Random(1)
        with tempfile.TemporaryDirectory() as directory:
            model, tree = {}, LSMTree(directory, memtable_limit=8)
            for step in range(600):
                key = f"k{rng.randrange(50)}"
                if rng.random() < 0.3:
                    tree.delete(key)
                    model.pop(key, None)
                else:
                    tree.put(key, str(step))
                    model[key] = str(step)
                if step % 97 == 0:
                    tree.close()
                    tree = LSMTree(directory, memtable_limit=8)
                self.assertEqual(tree.get(key), model.get(key))
            for i in range(50):
                self.assertEqual(tree.get(f"k{i}"), model.get(f"k{i}"))
            self.assertLessEqual(len(tree.tables), 4)
            tree.close()


class BPlusTreeTest(unittest.TestCase):
    def test_matches_a_dict(self):
        for order in (3, 4, 7):
            rng = random.Random(order)
            tree, model = BPlusTree(order), {}
            for step in range(1000):
                key = rng.randrange(300)
                tree.insert(key, step)
                model[key] = step
            self.assertEqual(len(tree), len(model))
            self.assertEqual(tree.get(-1, "none"), "none")
            self.assertTrue(all(tree.get(k) == v for k, v in model.items()))
            self.assertEqual(
                list(tree.range(50, 120)),
                sorted((k, v) for k, v in model.items() if 50 <= k <= 120),
            )
