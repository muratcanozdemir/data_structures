------------------------------- MODULE Trace -------------------------------
(***************************************************************************)
(* Replays what the Go shards did, as recorded in the module Run, through  *)
(* the same operators that the model is checked with.  Every command must  *)
(* be answered, and leave the shard, as Shard says.  Along the way, what   *)
(* must hold in the model must hold of what happened.                      *)
(***************************************************************************)
EXTENDS Shard, Run, Sequences, TLC

VARIABLES
    i,          \* the next event
    shard,      \* shard -> its state, as the specification has it
    clock,
    map,        \* shard -> the keys the oracle says it serves
    epoch, moving,
    started,    \* every move the oracle began
    locked,     \* txn -> the latest time at which a shard locked it
    decided,    \* what primaries committed: [txn, commit]
    writes,     \* what was applied: [key, commit, txn]
    reads       \* what was read: [key, ts]

vars == <<i, shard, clock, map, epoch, moving, started, locked, decided, writes, reads>>

Init ==
    /\ i = 1
    /\ shard = [n \in Shards |-> Empty(Owned[n])]
    /\ clock = 0 /\ map = Owned /\ epoch = 0 /\ moving = {} /\ started = {}
    /\ locked = <<>> /\ decided = {} /\ writes = {} /\ reads = {}

(* Stops the check, saying which event and why. *)
Need(holds, why) == Assert(holds, <<why, "at event", i, Events[i]>>)

Summary(s) ==
    [prepared |-> {p.txn : p \in s.prepared}, owned |-> s.owned, epoch |-> s.epoch,
     frozen |-> s.frozen # NoMove, versions |-> Cardinality(s.versions)]

LockedAt(t) == IF t \in DOMAIN locked THEN locked[t] ELSE 0

(* Versions that a commit added, as against ones a move brought along. *)
Added(c, before, after) ==
    IF c.op \in {"commit", "resolve"}
    THEN {[key |-> v.key, commit |-> v.commit, txn |-> c.txn] :
          v \in after.versions \ before.versions}
    ELSE {}

Applied(e) ==
    LET c == e.cmd
        before == shard[e.shard]
        r == Apply(before, c)
        new == Added(c, before, r.state)
        decides == c.op = "commit" /\ Locked(before, c.txn)
    IN  /\ Need(r.out = e.out, <<"answered otherwise than", r.out>>)
        /\ Need(Summary(r.state) = e.after, <<"left otherwise than", Summary(r.state)>>)
        /\ Need(c.op \in {"freeze", "install", "release", "accept"} => c.move \in started,
                "a move that the oracle did not begin")
        /\ Need(decides => c.commit > LockedAt(c.txn) /\ c.commit <= clock,
                "the commit time was taken before every lock was in place")
        /\ Need(c.op = "resolve" /\ c.commit # 0 =>
                    [txn |-> c.txn, commit |-> c.commit] \in decided,
                "applied a commit that no primary decided")
        /\ Need(c.op \in {"resolve", "status"} /\ (\E d \in decided : d.txn = c.txn)
                    /\ Locked(before, c.txn) /\ LockOf(before, c.txn).writes # {}
                    => \E v \in r.state.versions : v.commit \in
                           {d.commit : d \in {x \in decided : x.txn = c.txn}},
                "dropped the writes of a transaction that had committed")
        /\ \A v \in new :
            /\ Need(~\E x \in reads : x.key = v.key /\ v.commit <= x.ts,
                    "wrote into what had already been read")
            /\ Need(~\E w \in writes : /\ w.key = v.key /\ w.txn # v.txn
                                       /\ ~(w.commit < v.txn \/ v.commit < w.txn),
                    "two overlapping transactions wrote one key")
        /\ shard' = [shard EXCEPT ![e.shard] = r.state]
        /\ writes' = writes \cup new
        /\ decided' = IF decides THEN decided \cup {[txn |-> c.txn, commit |-> c.commit]}
                      ELSE decided
        /\ locked' = IF c.op = "prepare" /\ r.out.ok
                     THEN (c.p.txn :> clock) @@ locked ELSE locked
        /\ UNCHANGED <<clock, map, epoch, moving, started, reads>>

Time(e) ==
    /\ Need(e.t = clock + 1, "the oracle repeated or skipped a time")
    /\ clock' = e.t
    /\ UNCHANGED <<shard, map, epoch, moving, started, locked, decided, writes, reads>>

Move(e) ==
    /\ IF ~e.ok THEN UNCHANGED <<moving, started>>
       ELSE IF moving = {}
       THEN /\ Need(/\ e.move.epoch = epoch + 1 /\ e.move.from # e.move.to
                    /\ e.move.keys \subseteq map[e.move.from],
                    "the oracle began a move it should not have")
            /\ moving' = {e.move} /\ started' = started \cup {e.move}
       ELSE /\ Need(e.move \in moving, "two moves at once")
            /\ UNCHANGED <<moving, started>>
    /\ UNCHANGED <<shard, clock, map, epoch, locked, decided, writes, reads>>

Done(e) ==
    /\ IF \E m \in moving : m.epoch = e.epoch
       THEN LET m == CHOOSE x \in moving : TRUE
            IN  /\ Need(shard[m.from].epoch >= m.epoch /\ shard[m.to].epoch >= m.epoch,
                        "a move was finished before both shards had made it")
                /\ map' = [map EXCEPT ![m.from] = @ \ m.keys, ![m.to] = @ \cup m.keys]
                /\ epoch' = m.epoch /\ moving' = {}
       ELSE UNCHANGED <<map, epoch, moving>>
    /\ UNCHANGED <<shard, clock, started, locked, decided, writes, reads>>

Read(e, keys) ==
    /\ reads' = reads \cup {[key |-> k, ts |-> e.ts] : k \in keys}
    /\ UNCHANGED <<shard, clock, map, epoch, moving, started, locked, decided, writes>>

Get(e) ==
    LET s == shard[e.shard]
    IN  /\ Need(e.key \in s.owned, "read from a shard that does not serve the key")
        /\ Need(Blocking(s, {e.key}, e.ts) = {}, "read past a lock")
        /\ Need(Value(s.versions, e.key, e.ts) = e.val, "read the wrong value")
        /\ Read(e, {e.key})

Scan(e) ==
    LET s == shard[e.shard]
        keys == e.keys \cap s.owned
        found == {k \in keys : Value(s.versions, k, e.ts) # {}}
    IN  /\ Need(e.epoch >= s.epoch, "scanned by an old map")
        /\ Need(Blocking(s, e.keys, e.ts) = {}, "scanned past a lock")
        /\ Need(e.pairs = {[key |-> k, val |->
                    CHOOSE x \in Value(s.versions, k, e.ts) : TRUE] : k \in found},
                "scanned the wrong values")
        /\ Read(e, keys)

Next ==
    \/ /\ i <= Len(Events)
       /\ i' = i + 1
       /\ LET e == Events[i]
          IN  CASE e.kind = "apply" -> Applied(e)
                [] e.kind = "time" -> Time(e)
                [] e.kind = "move" -> Move(e)
                [] e.kind = "done" -> Done(e)
                [] e.kind = "get" -> Get(e)
                [] e.kind = "scan" -> Scan(e)
    \/ i > Len(Events) /\ UNCHANGED vars

Spec == Init /\ [][Next]_vars
=============================================================================
