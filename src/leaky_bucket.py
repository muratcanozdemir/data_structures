"""Leaky bucket rate limiter (the "as a meter" variant)."""

import threading
import time


class LeakyBucket:
    """Water pours in per request and drains at `leak_rate` units per second."""

    def __init__(self, capacity, leak_rate, clock=time.monotonic):
        if capacity <= 0 or leak_rate <= 0:
            raise ValueError("capacity and leak_rate must be positive")
        self.capacity = capacity
        self.leak_rate = leak_rate
        self.water = 0
        self._clock = clock
        self._last_leak = clock()
        self._lock = threading.Lock()

    def try_pour(self, quantity=1):
        """Add `quantity` if it fits; return False (and add nothing) otherwise."""
        if quantity < 0:
            raise ValueError("quantity must not be negative")
        with self._lock:
            self._leak()
            if self.water + quantity > self.capacity:
                return False
            self.water += quantity
            return True

    def _leak(self):
        now = self._clock()
        elapsed = now - self._last_leak
        self.water = max(0, self.water - elapsed * self.leak_rate)
        self._last_leak = now
