"""Point-region quadtree."""


class Node:
    """A point with an attached payload."""

    def __init__(self, x, y, data=None):
        self.x = x
        self.y = y
        self.data = data


class Quadtree:
    """Covers x_range by y_range, both inclusive of their endpoints."""

    def __init__(self, capacity, x_range, y_range, max_depth=16):
        if capacity < 1:
            raise ValueError("capacity must be at least 1")
        if x_range[0] >= x_range[1] or y_range[0] >= y_range[1]:
            raise ValueError("ranges must be (low, high) with low < high")
        self.capacity = capacity
        self.x_range = x_range
        self.y_range = y_range
        self.max_depth = max_depth
        self.points = []
        self.children = None  # (SW, SE, NW, NE) once subdivided

    @property
    def divided(self):
        return self.children is not None

    def insert(self, node):
        """Store `node`; return False if it lies outside this tree."""
        if not self._contains(node):
            return False
        if not self.divided:
            # At max_depth a leaf just grows, so identical points cannot
            # cause endless subdivision.
            if len(self.points) < self.capacity or self.max_depth == 0:
                self.points.append(node)
                return True
            self.subdivide()
        return self._child_for(node).insert(node)

    def query(self, x_range, y_range):
        """Return every point inside the closed rectangle x_range by y_range."""
        if (x_range[1] < self.x_range[0] or x_range[0] > self.x_range[1]
                or y_range[1] < self.y_range[0] or y_range[0] > self.y_range[1]):
            return []
        if self.divided:
            return [p for child in self.children for p in child.query(x_range, y_range)]
        return [
            p for p in self.points
            if x_range[0] <= p.x <= x_range[1] and y_range[0] <= p.y <= y_range[1]
        ]

    def subdivide(self):
        (x0, x1), (y0, y1) = self.x_range, self.y_range
        x_mid, y_mid = (x0 + x1) / 2, (y0 + y1) / 2
        self.children = tuple(
            Quadtree(self.capacity, xs, ys, self.max_depth - 1)
            for ys in ((y0, y_mid), (y_mid, y1))
            for xs in ((x0, x_mid), (x_mid, x1))
        )
        points, self.points = self.points, []
        for point in points:
            self._child_for(point).insert(point)

    def _child_for(self, node):
        east = node.x >= (self.x_range[0] + self.x_range[1]) / 2
        north = node.y >= (self.y_range[0] + self.y_range[1]) / 2
        return self.children[2 * north + east]

    def _contains(self, node):
        return (self.x_range[0] <= node.x <= self.x_range[1]
                and self.y_range[0] <= node.y <= self.y_range[1])
