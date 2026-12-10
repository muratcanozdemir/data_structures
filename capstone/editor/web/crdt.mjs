// A replicated growable array (RGA): the text as a sequence CRDT. Every
// character has a permanent name and remembers which character it was typed
// after, so replicas can apply each other's edits in any causal order and agree.

export const key = dot => `${dot.Node} ${dot.Counter}`;

// ANCHOR: order
// Among characters typed after the same one, the later one goes first.
const newer = (a, b) => a.t > b.t || (a.t === b.t && a.r > b.r);
// ANCHOR_END: order

export class Replica {
  constructor(id) {
    this.id = id;
    this.time = 0;                    // Lamport clock
    this.clock = Object.create(null); // vector clock: replica -> operations seen
    this.log = [];                    // operations applied, causes before effects
    this.waiting = [];                // operations whose causes have not arrived
    this.head = { next: null };       // linked list of characters, deleted ones too
    this.chars = new Map();           // key(name) -> character
  }

  seen(op) { return op.n <= (this.clock[op.r] || 0); }

  ready(op) {
    return op.n === (this.clock[op.r] || 0) + 1 && (!op.ref || this.chars.has(key(op.ref)));
  }

  // ANCHOR: apply
  apply(op) {
    if (op.del) {
      // A tombstone: others may still be inserting after this character.
      this.chars.get(key(op.ref)).deleted = true;
    } else {
      let before = op.ref ? this.chars.get(key(op.ref)) : this.head;
      // Skip what was put here concurrently and is newer. Everything typed
      // after those is newer still, so their text is skipped as a whole.
      while (before.next && newer(before.next, op)) before = before.next;
      const char = { r: op.r, n: op.n, t: op.t, c: op.c, deleted: false, next: before.next };
      before.next = char;
      this.chars.set(key({ Node: op.r, Counter: op.n }), char);
    }
    this.clock[op.r] = op.n;
    this.time = Math.max(this.time, op.t);
    this.log.push(op);
  }
  // ANCHOR_END: apply

  // receive takes operations in any order, repeats included, and reports how
  // many were applied. Lamport time order never puts an effect before its cause.
  receive(ops) {
    const todo = this.waiting.concat(ops).sort((a, b) => a.t - b.t);
    this.waiting = [];
    let applied = 0;
    for (const op of todo) {
      if (this.seen(op)) continue;
      if (this.ready(op)) {
        this.apply(op);
        applied++;
      } else {
        this.waiting.push(op);
      }
    }
    return applied;
  }

  // since lists the operations a replica with this vector clock lacks.
  since(clock) {
    return this.log.filter(op => op.n > (clock[op.r] || 0));
  }

  visible() {
    const out = [];
    for (let char = this.head.next; char; char = char.next) {
      if (!char.deleted) out.push(char);
    }
    return out;
  }

  text() { return this.visible().map(char => char.c).join(""); }

  local(fields) {
    const op = { r: this.id, n: (this.clock[this.id] || 0) + 1, t: this.time + 1, ...fields };
    this.apply(op);
    return op;
  }

  // edit replaces `remove` characters at position `at` with `insert`. Positions
  // count code points of `chars`, the characters the author was looking at,
  // which may be older than the replica. The operations carry names instead.
  edit(at, remove, insert, chars = this.visible()) {
    for (const char of chars.slice(at, at + remove)) {
      this.local({ del: true, ref: { Node: char.r, Counter: char.n } });
    }
    let ref = at > 0 ? { Node: chars[at - 1].r, Counter: chars[at - 1].n } : undefined;
    for (const c of insert) {
      const op = this.local({ c, ref });
      ref = { Node: op.r, Counter: op.n };
    }
  }

  // position says where a cursor left after the character called anchor now is,
  // so that it stays put while others type above it.
  position(anchor) {
    if (!anchor) return 0;
    const target = this.chars.get(key(anchor));
    let count = 0;
    for (let char = this.head.next; char; char = char.next) {
      if (!char.deleted) count++;
      if (char === target) break;
    }
    return count;
  }
}

// difference finds the one edit that turns before into after, both arrays of
// code points. The cursor, left where the edit ended, settles ties such as
// which of two equal letters was typed.
export function difference(before, after, cursor) {
  const most = Math.min(before.length, after.length);
  let end = 0;
  while (end < Math.min(most, after.length - cursor) &&
    before[before.length - 1 - end] === after[after.length - 1 - end]) end++;
  let at = 0;
  while (at < most - end && before[at] === after[at]) at++;
  return { at, remove: before.length - at - end, insert: after.slice(at, after.length - end) };
}
