import unittest

from leaky_bucket import LeakyBucket
from token_bucket import TokenBucket


class Clock:
    now = 0.0

    def __call__(self):
        return self.now


class TokenBucketTest(unittest.TestCase):
    def test_idle_time_is_not_credited_twice(self):
        clock = Clock()
        bucket = TokenBucket(10, 1, clock)
        clock.now = 100
        self.assertTrue(bucket.try_consume(10))
        self.assertFalse(bucket.try_consume(1))

    def test_refills_up_to_capacity(self):
        clock = Clock()
        bucket = TokenBucket(10, 2, clock)
        bucket.try_consume(10)
        clock.now = 2
        self.assertTrue(bucket.try_consume(4))
        self.assertFalse(bucket.try_consume(1))
        clock.now = 1000
        self.assertFalse(bucket.try_consume(11))

    def test_rejects_bad_arguments(self):
        self.assertRaises(ValueError, TokenBucket, 0, 1)
        self.assertRaises(ValueError, TokenBucket(1, 1).try_consume, -1)


class LeakyBucketTest(unittest.TestCase):
    def test_fills_and_leaks(self):
        clock = Clock()
        bucket = LeakyBucket(10, 2, clock)
        self.assertTrue(bucket.try_pour(10))
        self.assertFalse(bucket.try_pour(1))
        clock.now = 1
        self.assertTrue(bucket.try_pour(2))
        self.assertFalse(bucket.try_pour(1))

    def test_rejects_bad_arguments(self):
        self.assertRaises(ValueError, LeakyBucket, 1, 0)
        self.assertRaises(ValueError, LeakyBucket(1, 1).try_pour, -1)
