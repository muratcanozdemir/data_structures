"""Token bucket rate limiter."""

import threading
import time


class TokenBucket:
    """Allow bursts of up to `capacity`, then `fill_rate` units per second."""

    def __init__(self, capacity, fill_rate, clock=time.monotonic):
        if capacity <= 0 or fill_rate <= 0:
            raise ValueError("capacity and fill_rate must be positive")
        self.capacity = capacity
        self.fill_rate = fill_rate
        self.tokens = capacity  # the bucket starts full
        self._clock = clock
        self._last_refill = clock()
        self._lock = threading.Lock()

    def try_consume(self, tokens=1):
        """Take `tokens` if they are all available; never takes a partial amount."""
        if tokens < 0:
            raise ValueError("tokens must not be negative")
        with self._lock:
            self._refill()
            if tokens > self.tokens:
                return False
            self.tokens -= tokens
            return True

    def _refill(self):
        now = self._clock()
        elapsed = now - self._last_refill
        self.tokens = min(self.capacity, self.tokens + elapsed * self.fill_rate)
        # Always advance, even when full, so idle time is never counted twice.
        self._last_refill = now
