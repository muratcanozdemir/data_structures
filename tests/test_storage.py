import os
import random
import struct
import tempfile
import unittest
import zlib
from unittest import mock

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

    # After a failed fsync the records can be read but may never reach the
    # disk, so an opened log must have written them again.
    def test_opening_writes_the_records_anew(self):
        self.write(b"one", b"two")
        before = os.stat(self.path).st_ino
        synced = []

        def fsync(descriptor, real=os.fsync):
            synced.append(os.fstat(descriptor).st_ino)
            real(descriptor)

        with mock.patch("os.fsync", fsync):
            log = self.reopen()
        after = os.stat(self.path).st_ino
        self.assertNotEqual(after, before)
        self.assertIn(after, synced)
        self.assertEqual(log.replay(), [b"one", b"two"])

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
            file.seek(12)
            file.write(b"X")
        self.assertRaises(CorruptLogError, WriteAheadLog, self.path)


    def test_every_flipped_bit_is_noticed(self):
        self.write(b"one", b"two")
        with open(self.path, "rb") as file:
            good = file.read()
        for bit in range(len(good) * 8):
            bad = bytearray(good)
            bad[bit // 8] ^= 1 << (bit % 8)
            with open(self.path, "wb") as file:
                file.write(bad)
            with self.assertRaises(CorruptLogError, msg=f"bit {bit}"):
                WriteAheadLog(self.path)

    def test_torn_write_that_left_zeros_is_dropped(self):
        self.write(b"one", b"two")
        with open(self.path, "rb") as file:
            good = file.read()
        first = len(good) // 2
        for kept in range(first, len(good)):
            with open(self.path, "wb") as file:
                file.write(good[:kept] + bytes(len(good) - kept))
            log = WriteAheadLog(self.path)
            log.close()
            self.assertEqual(log.replay(), [b"one"], msg=f"zeros from {kept}")

    def test_old_log_is_converted(self):
        with open(self.path, "wb") as file:
            for payload in (b"one", b"two"):
                file.write(struct.pack(">II", len(payload), zlib.crc32(payload)) + payload)
        log = self.reopen()
        self.assertEqual(log.replay(), [b"one", b"two"])
        log.append(b"three")
        self.assertEqual(self.reopen().replay(), [b"one", b"two", b"three"])


class LsmTest(unittest.TestCase):
    def test_damaged_files_are_noticed(self):
        with tempfile.TemporaryDirectory() as directory:
            tree = LSMTree(directory, memtable_limit=2)
            tree.put("a", "1")
            tree.put("b", "2")  # flushed: there is now a table and a manifest
            tree.close()
            names = sorted(n for n in os.listdir(directory) if n != "wal.log")
            self.assertEqual(names, ["1.sst", "MANIFEST"])
            for name in names:
                path = os.path.join(directory, name)
                with open(path, "rb") as file:
                    good = file.read()
                for bit in range(len(good) * 8):
                    bad = bytearray(good)
                    bad[bit // 8] ^= 1 << (bit % 8)
                    with open(path, "wb") as file:
                        file.write(bad)
                    # A flip in the first bytes can make it look like an old,
                    # unsealed file, which then fails to parse.
                    with self.assertRaises((CorruptLogError, ValueError), msg=f"{name} bit {bit}"):
                        LSMTree(directory)
                with open(path, "wb") as file:
                    file.write(good)

    def test_opening_removes_tables_the_manifest_does_not_list(self):
        with tempfile.TemporaryDirectory() as directory:
            tree = LSMTree(directory, memtable_limit=1)
            tree.put("a", "1")
            tree.close()
            want = sorted(os.listdir(directory))
            for name in ("999.sst", "7.sst.tmp"):
                with open(os.path.join(directory, name), "wb") as file:
                    file.write(b"half")
            tree = LSMTree(directory)
            self.assertEqual(tree.get("a"), "1")
            tree.close()
            self.assertEqual(sorted(os.listdir(directory)), want)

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
