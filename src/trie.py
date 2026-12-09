"""Trie (prefix tree) over strings."""


class TrieNode:
    def __init__(self):
        self.children = {}
        self.is_end_of_word = False


class Trie:
    def __init__(self):
        self.root = TrieNode()

    def insert(self, word):
        node = self.root
        for char in word:
            node = node.children.setdefault(char, TrieNode())
        node.is_end_of_word = True

    def search(self, word):
        """True only if `word` itself was inserted."""
        node = self._walk(word)
        return node is not None and node.is_end_of_word

    def starts_with(self, prefix):
        """True if any inserted word begins with `prefix`."""
        node = self._walk(prefix)
        # Only the root of an empty trie has neither children nor a word.
        return node is not None and (node.is_end_of_word or bool(node.children))

    def _walk(self, text):
        node = self.root
        for char in text:
            node = node.children.get(char)
            if node is None:
                return None
        return node
