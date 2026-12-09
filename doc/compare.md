# Experiment: one partition, two stores

What do clients of the [Raft store](capstone.md) and the
[leaderless store](dynamo.md) experience when the same network splits?

## Method

Five nodes, three copies of each key. Write 50 keys, then cut `n1` and `n2` off
from the other three. A client on each side writes every key, then reads every
key. Reconnect and see what survived.

```sh
cd capstone && go run ./cmd/compare
```

## Result

One run on a single machine:

| | Raft | Leaderless |
|---|---|---|
| Writes accepted, n1+n2 side | 34 of 50 | 50 of 50 |
| Writes accepted, n3–5 side | 16 of 50 | 50 of 50 |
| Reads served, n1+n2 side | 34 of 50 | 50 of 50 |
| Reads served, n3–5 side | 16 of 50 | 50 of 50 |
| Reads missing an acknowledged write | 0 | 100 of 100 |
| Keys with two values after healing | 0 | 50 |
| Acknowledged writes lost | 0 | 0 |
| Time to agree after healing | 0.7 s | 0.3 s |

## Reading it

**Raft** gave every key exactly one writable side: 34 + 16 = 50. The two-node
side served more keys than the three-node side, which looks odd until you see
that each shard has its own majority, and two of the three shards had theirs on
the small side. No read was ever stale and nothing needed reconciling.

**The leaderless store** answered everything on both sides. Neither side could
see the other's writes, so every read was missing one, and every key ended with
two values that the application must merge. Nothing was thrown away.

Neither is better. A bank balance wants the first, a shopping cart the second.

Healing times vary between runs and say little beyond "about a second or less":
they depend on election and repair timers, not on the designs. The Raft counts
shift by a key or two as well.

## A mistake worth recording

An early version of this experiment reported a lost write. The store was fine:
the experiment declared the replicas converged as soon as all nodes gave the
same answer, while a stand-in still held a write it had not handed back.
Agreement is not the same as completeness. The experiment now waits until no
hints remain.
