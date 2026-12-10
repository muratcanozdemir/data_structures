// Run by the Go test with the addresses of three servers. Two authors write
// through different servers while apart; everyone must end with the same text.
import assert from "node:assert/strict";
import { Replica } from "../web/crdt.mjs";
import { sync } from "../web/sync.mjs";

const [one, two, three] = process.argv.slice(2).map(base => base + "/docs/test");
const author = (id, url) => ({ replica: new Replica(id), known: { clock: {} }, url });
const ann = author("ann", one), bob = author("bob", two), reader = author("reader", three);
const exchange = ({ replica, known, url }) => sync(replica, known, url);

async function until(text, ...authors) {
  for (let tries = 0; tries < 200; tries++) {
    for (const each of authors) await exchange(each);
    if (authors.every(each => each.replica.text() === text(authors[0]))) return;
    await new Promise(resolve => setTimeout(resolve, 20));
  }
  assert.fail("no agreement: " + JSON.stringify(authors.map(each => each.replica.text())));
}

// More than fits in one message.
const long = "line of text\n".repeat(400);
ann.replica.edit(0, 0, long);
await until(() => long, ann, bob, reader);

// Both edit without syncing, then reconnect to different servers.
ann.replica.edit(0, 4, "LINE");
bob.replica.edit(long.length, 0, "bob was here 🎉");
const want = "LINE" + long.slice(4) + "bob was here 🎉";
await until(() => want, ann, bob, reader);

// A server that has never heard of the sender's operations is told them again.
ann.known.clock = { ...ann.replica.clock };
ann.url = three;
ann.replica.edit(0, 0, "> ");
await until(() => "> " + want, ann, bob, reader);
