import assert from "node:assert/strict";
import { test } from "node:test";
import { Replica, difference } from "../web/crdt.mjs";

// A repeatable random source, so that a failure can be run again.
function random(seed) {
  return n => {
    seed = (seed * 48271) % 2147483647;
    return seed % n;
  };
}

const give = (from, to) => to.receive(from.since(to.clock));

test("concurrent typing at one place keeps both runs whole", () => {
  const a = new Replica("a"), b = new Replica("b");
  a.edit(0, 0, "[]");
  give(a, b);
  a.edit(1, 0, "hello");
  b.edit(1, 0, "world");
  give(a, b);
  give(b, a);
  assert.equal(a.text(), b.text());
  assert.ok(["[helloworld]", "[worldhello]"].includes(a.text()), a.text());
});

test("text typed after a character survives its deletion", () => {
  const a = new Replica("a"), b = new Replica("b");
  a.edit(0, 0, "ac");
  give(a, b);
  a.edit(0, 2, "");
  b.edit(1, 0, "b");
  give(a, b);
  give(b, a);
  assert.equal(a.text(), "b");
  assert.equal(b.text(), "b");
});

test("delivery order and repeats do not matter", () => {
  const a = new Replica("a"), b = new Replica("b");
  a.edit(0, 0, "shared 🎉 text");
  a.edit(0, 6, "my");
  b.receive([...a.log].reverse());
  b.receive(a.log);
  assert.equal(b.text(), "my 🎉 text");
  assert.equal(b.log.length, a.log.length);
});

test("an operation waits for its cause", () => {
  const a = new Replica("a"), b = new Replica("b");
  a.edit(0, 0, "ab");
  assert.equal(b.receive([a.log[1]]), 0);
  assert.equal(b.receive([a.log[0]]), 2);
  assert.equal(b.text(), "ab");
});

test("replicas editing at random converge", () => {
  for (let seed = 1; seed <= 300; seed++) {
    const pick = random(seed);
    const replicas = ["a", "b", "c", "d"].map(id => new Replica(id));
    for (let step = 0; step < 100; step++) {
      const one = replicas[pick(4)];
      if (pick(3) === 0) {
        give(replicas[pick(4)], one);
        continue;
      }
      const length = one.visible().length;
      const at = pick(length + 1);
      one.edit(at, pick(3) === 0 ? pick(Math.min(3, length - at) + 1) : 0, "xyz".slice(pick(4)));
    }
    for (let round = 0; round < 2; round++) {
      for (const from of replicas) for (const to of replicas) give(from, to);
    }
    for (const replica of replicas) {
      assert.equal(replica.text(), replicas[0].text(), `seed ${seed}`);
      assert.equal(replica.waiting.length, 0, `seed ${seed}`);
    }
  }
});

test("an edit made against old text lands beside the same characters", () => {
  const a = new Replica("a"), b = new Replica("b");
  a.edit(0, 0, "end");
  give(a, b);
  const seen = b.visible();
  a.edit(0, 0, "the ");
  give(a, b);
  b.edit(3, 0, "!", seen);
  assert.equal(b.text(), "the end!");
});

test("a cursor stays beside its character", () => {
  const a = new Replica("a");
  a.edit(0, 0, "world");
  const anchor = { Node: "a", Counter: 5 };
  a.edit(0, 0, "hello ");
  assert.equal(a.position(anchor), 11);
  a.edit(10, 1, ""); // the character itself goes
  assert.equal(a.position(anchor), 10);
  assert.equal(a.position(null), 0);
});

test("difference finds the edit", () => {
  const check = (before, after, cursor, want) =>
    assert.deepEqual(difference([...before], [...after], cursor), { ...want, insert: [...want.insert] });
  check("", "a", 1, { at: 0, remove: 0, insert: "a" });
  check("aaa", "aaaa", 2, { at: 1, remove: 0, insert: "a" });
  check("aaaa", "aaa", 1, { at: 1, remove: 1, insert: "" });
  check("one two", "one 2", 5, { at: 4, remove: 3, insert: "2" });
  check("🎉🎊", "🎉x🎊", 2, { at: 1, remove: 0, insert: "x" });
});
