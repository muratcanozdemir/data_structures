------------------------------- MODULE Shard -------------------------------
(***************************************************************************)
(* The state machine of one shard, as in shard.go and move.go: what one    *)
(* command of its Raft log does.  It is pure, so that the model            *)
(* (Commit) and the check of real runs (Trace) use the same one.           *)
(*                                                                         *)
(* A transaction is named by its start time.  Where the code has ranges of *)
(* hashes and of keys, there are sets of keys here.                        *)
(*                                                                         *)
(* Left out: versions and aborts are never collected, and no timestamp is  *)
(* too old to read.  Both matter only after 100,000 timestamps.            *)
(***************************************************************************)
EXTENDS Integers, FiniteSets

NoMove == {}

Empty(owned) ==
    [versions |-> {}, prepared |-> {}, committed |-> {}, aborted |-> {},
     newest |-> 0, owned |-> owned, epoch |-> 0, frozen |-> NoMove]

Max(a, b) == IF a >= b THEN a ELSE b
Min(S) == CHOOSE x \in S : \A y \in S : x <= y

(* The version of key as of ts: a set of one, or empty. *)
Visible(versions, key, ts) ==
    LET old == {v \in versions : v.key = key /\ v.commit <= ts}
    IN {v \in old : \A w \in old : w.commit <= v.commit}

(* What a reader sees of key: a set holding the value, or nothing. *)
Value(versions, key, ts) == {v.val : v \in {w \in Visible(versions, key, ts) : ~w.del}}

WriteKeys(p) == {w.key : w \in p.writes}

(* A read is [keys |-> ..., single |-> ...]: one key, or a range. *)
ReadKeys(p) == UNION {r.keys : r \in p.reads}

Locked(s, t) == \E p \in s.prepared : p.txn = t
LockOf(s, t) == CHOOSE p \in s.prepared : p.txn = t

(* Undecided transactions that a reader of keys at ts must wait for. *)
Blocking(s, keys, ts) ==
    {p.txn : p \in {q \in s.prepared : q.txn < ts /\ WriteKeys(q) \cap keys # {}}}

Leaving(s, key) == \E m \in s.frozen : key \in m.keys

Mine(s, key) == key \in s.owned /\ ~Leaving(s, key)

Takes(s, p) ==
    /\ \A w \in p.writes : Mine(s, w.key)
    /\ \A r \in p.reads :
        IF r.single THEN \A k \in r.keys : Mine(s, k)
        ELSE p.epoch >= s.epoch /\ s.frozen = NoMove

(* What a command answers.  conflict is a transaction, or 0. *)
Outcome == [ok |-> FALSE, moved |-> FALSE, conflict |-> 0, commit |-> 0, pending |-> FALSE]
Yes(s) == [state |-> s, out |-> [Outcome EXCEPT !.ok = TRUE]]
No(s) == [state |-> s, out |-> Outcome]

Changed(s, key, start) == \E v \in s.versions : v.key = key /\ v.commit > start

\* ANCHOR: prepare
Prepare(s, p) ==
    LET conflicts == {o.txn : o \in {q \in s.prepared :
            /\ q.txn # p.txn
            /\ \/ WriteKeys(p) \cap (WriteKeys(q) \cup ReadKeys(q)) # {}
               \/ WriteKeys(q) \cap ReadKeys(p) # {}}}
    IN  IF ~Takes(s, p) THEN [state |-> s, out |-> [Outcome EXCEPT !.moved = TRUE]]
        ELSE IF conflicts # {}
             THEN [state |-> s, out |-> [Outcome EXCEPT !.conflict = Min(conflicts)]]
        ELSE IF \/ \E k \in WriteKeys(p) \cup ReadKeys(p) : Changed(s, k, p.txn)
                \/ p.txn \in s.aborted
             THEN No(s)
        ELSE Yes([s EXCEPT !.prepared = {q \in @ : q.txn # p.txn} \cup {p}])
\* ANCHOR_END: prepare

(* Releases a prepared transaction; commit is zero to abort. *)
Finish(s, t, commit) ==
    LET rest == {q \in s.prepared : q.txn # t}
    IN  IF commit = 0 THEN [s EXCEPT !.aborted = @ \cup {t}, !.prepared = rest]
        ELSE IF ~Locked(s, t) THEN s
        ELSE [s EXCEPT !.prepared = rest,
                       !.newest = Max(@, commit),
                       !.versions = @ \cup {[key |-> w.key, commit |-> commit,
                                             val |-> w.val, del |-> w.del] :
                                            w \in LockOf(s, t).writes}]

CommittedAt(s, t) == {c.commit : c \in {d \in s.committed : d.txn = t}}

(* At the primary: the commit point. *)
Decide(s, c) ==
    LET next == IF Locked(s, c.txn)
                THEN Finish([s EXCEPT !.committed =
                                 @ \cup {[txn |-> c.txn, commit |-> c.commit]}],
                            c.txn, c.commit)
                ELSE s
    IN  IF CommittedAt(next, c.txn) # {} THEN Yes(next) ELSE No(next)

(* At the primary, from someone blocked. *)
Status(s, c) ==
    IF CommittedAt(s, c.txn) # {}
    THEN [state |-> s, out |-> [Outcome EXCEPT !.ok = TRUE,
                                !.commit = CHOOSE x \in CommittedAt(s, c.txn) : TRUE]]
    ELSE IF Locked(s, c.txn) /\ ~(c.lapsed /\ c.at = LockOf(s, c.txn).at)
         THEN [state |-> s, out |-> [Outcome EXCEPT !.ok = TRUE, !.pending = TRUE]]
         ELSE Yes(Finish(s, c.txn, 0))

(* The transactions that must finish before keys can leave. *)
Locks(s, keys) ==
    {p \in s.prepared : \/ WriteKeys(p) \cap keys # {}
                        \/ \E r \in p.reads : ~r.single \/ r.keys \cap keys # {}}

(* One step of a move.  c.move is [epoch, from, to, keys]. *)
Reshape(s, c) ==
    LET m == c.move
    IN  IF s.epoch >= m.epoch THEN Yes(s)
        ELSE CASE c.op = "freeze" -> Yes([s EXCEPT !.frozen = {m}])
               [] c.op = "install" ->
                    LET keys == {v.key : v \in c.versions}
                    IN  Yes([s EXCEPT !.versions = {v \in @ : v.key \notin keys} \cup c.versions,
                                      !.newest = Max(@, c.newest)])
               [] c.op = "release" ->
                    IF s.frozen = NoMove \/ Locks(s, m.keys) # {} THEN No(s)
                    ELSE Yes([s EXCEPT !.versions = {v \in @ : ~Leaving(s, v.key)},
                                       !.owned = @ \ m.keys,
                                       !.epoch = m.epoch,
                                       !.frozen = NoMove])
               [] c.op = "accept" ->
                    Yes([s EXCEPT !.owned = @ \cup m.keys, !.epoch = m.epoch])

(* What applying the command c to s does: [state, out]. *)
Apply(s, c) ==
    CASE c.op = "prepare" -> Prepare(s, c.p)
      [] c.op = "commit" -> Decide(s, c)
      [] c.op = "resolve" -> Yes(Finish(s, c.txn, c.commit))
      [] c.op = "status" -> Status(s, c)
      [] c.op = "forget" -> Yes([s EXCEPT !.committed = {d \in @ : d.txn # c.txn}])
      [] c.op \in {"freeze", "install", "release", "accept"} -> Reshape(s, c)
=============================================================================
