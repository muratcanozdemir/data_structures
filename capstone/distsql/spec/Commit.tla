------------------------------- MODULE Commit -------------------------------
(***************************************************************************)
(* Two-phase commit over shards that hand keys to one another.             *)
(*                                                                         *)
(* The network is the set of every command ever sent: each may be applied  *)
(* at any later time, any number of times, or never.  So a coordinator or  *)
(* the mover may stop at any step, and a copy of a command may arrive long *)
(* after it mattered.  Anyone may ask a primary about a lock, and may say  *)
(* that it has waited too long.  Each shard stands for a Raft group, which *)
(* is taken to be a single log.                                            *)
(***************************************************************************)
EXTENDS Shard, TLC

CONSTANTS
    Keys, Shards,
    Txns,           \* names for the transactions
    Home,           \* key -> the shard that serves it at first
    MaxMoves,
    Serializable,   \* whether transactions lock what they read
    Plans           \* the choices of [writes, read] a transaction has

VARIABLES
    shard,      \* shard -> its state
    oracle,     \* [clock, map, epoch, moving]
    txn,        \* name -> its coordinator
    sent,       \* commands, each with the shard it is for
    replies,    \* [cmd, out] of those applied
    history,    \* what has committed: [txn, commit, keys]
    reads       \* what was read: [txn, start, key, val]

vars == <<shard, oracle, txn, sent, replies, history, reads>>

NoTxn == [pc |-> "idle", start |-> 0, map |-> Home, epoch |-> 0, writes |-> {},
          read |-> "none", done |-> {}, commit |-> 0, primary |-> CHOOSE s \in Shards : TRUE,
          parts |-> {}]

Init ==
    /\ shard = [s \in Shards |-> Empty({k \in Keys : Home[k] = s})]
    /\ oracle = [clock |-> 0, map |-> Home, epoch |-> 0, moving |-> {}]
    /\ txn = [t \in Txns |-> NoTxn]
    /\ sent = {} /\ replies = {} /\ history = {} /\ reads = {}

Send(cmds) == sent' = sent \cup cmds

(* Replies of a kind to commands about t. *)
Answers(op, t) == {r \in replies : r.cmd.op = op /\ r.cmd.txn = t}

(* ---------------- the coordinator ---------------- *)

Begin(t) ==
    /\ txn[t].pc = "idle"
    /\ \E plan \in Plans :
        /\ txn' = [txn EXCEPT ![t] = [NoTxn EXCEPT !.pc = "reading",
                    !.start = oracle.clock + 1, !.map = oracle.map, !.epoch = oracle.epoch,
                    !.writes = plan.writes, !.read = plan.read]]
        /\ oracle' = [oracle EXCEPT !.clock = @ + 1]
    /\ UNCHANGED <<shard, sent, replies, history, reads>>

Found(t, k, versions) ==
    [txn |-> txn[t].start, key |-> k, val |-> Value(versions, k, txn[t].start)]

(* A read of one key, from the shard the coordinator's map names. *)
Get(t) ==
    LET c == txn[t]
    IN  /\ c.pc = "reading" /\ c.read \in Keys /\ c.done = {}
        /\ LET s == shard[c.map[c.read]]
           IN  /\ c.read \in s.owned
               /\ Blocking(s, {c.read}, c.start) = {}
               /\ reads' = reads \cup {Found(t, c.read, s.versions)}
        /\ txn' = [txn EXCEPT ![t].done = Shards]
        /\ UNCHANGED <<shard, oracle, sent, replies, history>>

Serving(map) == {map[k] : k \in Keys}

(* One shard's part of a scan.  It refuses a map older than its last move.  *)
(* What no shard returns is read as absent, when the last part is in.        *)
Scan(t) ==
    LET c == txn[t]
    IN  /\ c.pc = "reading" /\ c.read = "all"
        /\ \E n \in Serving(c.map) \ c.done :
            LET s == shard[n]
                mine == s.owned
            IN  /\ c.epoch >= s.epoch
                /\ Blocking(s, Keys, c.start) = {}
                /\ reads' = reads \cup {Found(t, k, s.versions) : k \in mine}
                     \cup (IF c.done \cup {n} = Serving(c.map)
                           THEN {[txn |-> c.start, key |-> k, val |-> {}] :
                                 k \in {j \in Keys : j \notin mine /\
                                        ~\E r \in reads : r.txn = c.start /\ r.key = j}}
                           ELSE {})
                /\ txn' = [txn EXCEPT ![t].done = @ \cup {n}]
        /\ UNCHANGED <<shard, oracle, sent, replies, history>>

(* A shard said that the map is old: read again by a newer one. *)
Reroute(t) ==
    LET c == txn[t]
    IN  /\ c.pc = "reading" /\ c.epoch < oracle.epoch
        /\ txn' = [txn EXCEPT ![t].map = oracle.map, ![t].epoch = oracle.epoch,
                              ![t].done = {}]
        /\ reads' = {r \in reads : r.txn # c.start}
        /\ UNCHANGED <<shard, oracle, sent, replies, history>>

DoneReading(t) ==
    CASE txn[t].read = "none" -> TRUE
      [] txn[t].read = "all" -> Serving(txn[t].map) \subseteq txn[t].done
      [] OTHER -> txn[t].done # {}

Locks4(c) ==
    IF c.read = "none" \/ ~(Serializable) THEN {}
    ELSE IF c.read = "all" THEN {[keys |-> Keys, single |-> FALSE]}
    ELSE {[keys |-> {c.read}, single |-> TRUE]}

PrepareCmd(c, map, epoch, primary, n) ==
    [op |-> "prepare", to |-> n, txn |-> c.start,
     p |-> [txn |-> c.start, primary |-> primary, epoch |-> epoch, at |-> 0,
            writes |-> {[key |-> k, val |-> c.start, del |-> FALSE] :
                        k \in {j \in c.writes : map[j] = n}},
            reads |-> {r \in Locks4(c) :
                       IF r.single THEN \A k \in r.keys : map[k] = n ELSE n \in Serving(map)}]]

(* Phase one begins, by the map the coordinator has when it commits. *)
Commit(t) ==
    LET c == txn[t]
    IN  /\ c.pc = "reading" /\ DoneReading(t)
        /\ \E current \in BOOLEAN :
            LET map == IF current THEN oracle.map ELSE c.map
                epoch == IF current THEN oracle.epoch ELSE c.epoch
                writers == {map[k] : k \in c.writes}
                parts == writers \cup
                    {n \in Shards : PrepareCmd(c, map, epoch, n, n).p.reads # {}}
                primary == CHOOSE n \in writers : TRUE
            IN  /\ txn' = [txn EXCEPT ![t].pc = "preparing", ![t].map = map,
                           ![t].epoch = epoch, ![t].primary = primary, ![t].parts = parts]
                /\ Send({PrepareCmd(c, map, epoch, primary, primary)})
        /\ UNCHANGED <<shard, oracle, replies, history, reads>>

Prepared(t) == {r.cmd.to : r \in {a \in Answers("prepare", txn[t].start) : a.out.ok}}

(* The primary first, then the rest. *)
PrepareRest(t) ==
    LET c == txn[t]
    IN  /\ c.pc = "preparing" /\ c.primary \in Prepared(t)
        /\ \E n \in c.parts \ Prepared(t) :
            Send({PrepareCmd(c, c.map, c.epoch, c.primary, n)})
        /\ UNCHANGED <<shard, oracle, txn, replies, history, reads>>

(* The commit time is taken after every lock is in place. *)
Decision(t) ==
    LET c == txn[t]
    IN  /\ c.pc = "preparing" /\ c.parts \subseteq Prepared(t)
        /\ oracle' = [oracle EXCEPT !.clock = @ + 1]
        /\ txn' = [txn EXCEPT ![t].pc = "committing", ![t].commit = oracle.clock + 1]
        /\ Send({[op |-> "commit", to |-> c.primary, txn |-> c.start,
                  commit |-> oracle.clock + 1]})
        /\ UNCHANGED <<shard, replies, history, reads>>

Resolve(n, t, commit) == [op |-> "resolve", to |-> n, txn |-> t, commit |-> commit]

(* Before the commit is sent, or once it has been refused. *)
Abort(t) ==
    LET c == txn[t]
    IN  /\ \/ c.pc = "preparing"
           \/ c.pc = "committing" /\ \E r \in Answers("commit", c.start) : ~r.out.ok
        /\ txn' = [txn EXCEPT ![t].pc = "aborted"]
        /\ Send({Resolve(n, c.start, 0) : n \in c.parts})
        /\ UNCHANGED <<shard, oracle, replies, history, reads>>

Finishing(t) ==
    LET c == txn[t]
    IN  /\ c.pc = "committing" /\ \E r \in Answers("commit", c.start) : r.out.ok
        /\ txn' = [txn EXCEPT ![t].pc = "committed"]
        /\ Send({Resolve(n, c.start, c.commit) : n \in c.parts \ {c.primary}})
        /\ UNCHANGED <<shard, oracle, replies, history, reads>>

Forget(t) ==
    LET c == txn[t]
    IN  /\ c.pc = "committed"
        /\ \A n \in c.parts \ {c.primary} :
            \E r \in Answers("resolve", c.start) : r.cmd.to = n /\ r.cmd.commit = c.commit
        /\ Send({[op |-> "forget", to |-> c.primary, txn |-> c.start]})
        /\ UNCHANGED <<shard, oracle, txn, replies, history, reads>>

(* ---------------- whoever finds a lock ---------------- *)

(* A question that says the lock is fresh can only be told to wait, which   *)
(* changes nothing, or what this one is told, so only this one is asked.    *)

Ask ==
    /\ \E n \in Shards : \E p \in shard[n].prepared :
        Send({[op |-> "status", to |-> p.primary, txn |-> p.txn, lapsed |-> TRUE, at |-> 0]})
    /\ UNCHANGED <<shard, oracle, txn, replies, history, reads>>

Tell ==
    /\ \E r \in replies : \E n \in Shards :
        /\ r.cmd.op = "status" /\ ~r.out.pending
        /\ Locked(shard[n], r.cmd.txn)
        /\ Send({Resolve(n, r.cmd.txn, r.out.commit)})
    /\ UNCHANGED <<shard, oracle, txn, replies, history, reads>>

(* ---------------- moves ---------------- *)

BeginMove ==
    /\ oracle.moving = {} /\ oracle.epoch < MaxMoves
    /\ \E from, to \in Shards : \E keys \in SUBSET {k \in Keys : oracle.map[k] = from} :
        /\ from # to /\ keys # {}
        /\ LET m == [epoch |-> oracle.epoch + 1, from |-> from, to |-> to, keys |-> keys]
           IN  /\ oracle' = [oracle EXCEPT !.moving = {m}]
               /\ Send({[op |-> "freeze", to |-> from, txn |-> 0, move |-> m]})
    /\ UNCHANGED <<shard, txn, replies, history, reads>>

Moved(op, m) == \E r \in replies : r.cmd.op = op /\ r.cmd.txn = 0 /\ r.cmd.move = m /\ r.out.ok

Step(op, n, m) == [op |-> op, to |-> n, txn |-> 0, move |-> m]

(* The mover copies what is leaving, once it is frozen and free of locks. *)
Copy ==
    /\ \E m \in oracle.moving :
        LET s == shard[m.from]
        IN  /\ Moved("freeze", m)
            /\ s.epoch < m.epoch /\ s.frozen = {m} /\ Locks(s, m.keys) = {}
            /\ Send({[op |-> "install", to |-> m.to, txn |-> 0, move |-> m,
                      versions |-> {v \in s.versions : v.key \in m.keys},
                      newest |-> s.newest]})
    /\ UNCHANGED <<shard, oracle, txn, replies, history, reads>>

Carry ==
    /\ \E m \in oracle.moving :
        \/ Moved("install", m) /\ Send({Step("release", m.from, m)})
        \/ Moved("release", m) /\ Send({Step("accept", m.to, m)})
    /\ UNCHANGED <<shard, oracle, txn, replies, history, reads>>

FinishMove ==
    /\ \E m \in oracle.moving :
        /\ Moved("accept", m)
        /\ oracle' = [oracle EXCEPT !.moving = {}, !.epoch = m.epoch,
                      !.map = [k \in Keys |-> IF k \in m.keys THEN m.to ELSE @[k]]]
    /\ UNCHANGED <<shard, txn, sent, replies, history, reads>>

(* ---------------- the network ---------------- *)

Deliver ==
    /\ \E c \in sent :
        LET result == Apply(shard[c.to], c)
            reply == [cmd |-> c, out |-> result.out]
        IN  /\ result.state # shard[c.to] \/ reply \notin replies
            /\ shard' = [shard EXCEPT ![c.to] = result.state]
            /\ replies' = replies \cup {reply}
            /\ history' =
                IF c.op = "commit" /\ Locked(shard[c.to], c.txn)
                THEN history \cup {[txn |-> c.txn, commit |-> c.commit,
                        keys |-> UNION {txn[t].writes : t \in
                                        {u \in Txns : txn[u].start = c.txn}}]}
                ELSE history
    /\ UNCHANGED <<oracle, txn, sent, reads>>

Next ==
    \/ \E t \in Txns :
        \/ Begin(t) \/ Get(t) \/ Scan(t) \/ Reroute(t) \/ Commit(t)
        \/ PrepareRest(t) \/ Decision(t) \/ Abort(t) \/ Finishing(t) \/ Forget(t)
    \/ Ask \/ Tell
    \/ BeginMove \/ Copy \/ Carry \/ FinishMove
    \/ Deliver

Spec == Init /\ [][Next]_vars

Symmetry == Permutations(Txns)

(* ---------------- what must hold ---------------- *)

(* No key has two shards serving it. *)
OneOwner == \A k \in Keys : Cardinality({n \in Shards : k \in shard[n].owned}) <= 1

(* A committed write is applied where the key is, or still locked there, or *)
(* on its way in a move.  Nothing that committed is ever lost.              *)
Durable ==
    \A h \in history : \A k \in h.keys :
        \/ \E n \in Shards :
            /\ k \in shard[n].owned
            /\ \/ \E v \in shard[n].versions : v.key = k /\ v.commit = h.commit
               \/ Locked(shard[n], h.txn) /\ k \in WriteKeys(LockOf(shard[n], h.txn))
        \/ \E m \in oracle.moving :
            /\ k \in m.keys /\ \A n \in Shards : k \notin shard[n].owned
            /\ \E v \in shard[m.to].versions : v.key = k /\ v.commit = h.commit

(* All or nothing: what was applied anywhere was committed by the primary.  *)
Atomic ==
    \A n \in Shards : \A v \in shard[n].versions :
        \E h \in history : h.commit = v.commit /\ v.key \in h.keys

(* Every read is of what had committed when its transaction began, however *)
(* much commits afterwards.                                               *)
Snapshot ==
    \A r \in reads :
        LET before == {h \in history : r.key \in h.keys /\ h.commit <= r.txn}
        IN  r.val = IF before = {} THEN {}
                    ELSE {(CHOOSE h \in before : \A g \in before : g.commit <= h.commit).txn}

(* Of two transactions that overlap, only one writes a key. *)
FirstCommitterWins ==
    \A g, h \in history :
        g # h /\ g.keys \cap h.keys # {} => g.commit < h.txn \/ h.commit < g.txn

(* With read locks, a transaction could as well have run at its commit. *)
NoWriteSkew ==
    Serializable =>
        \A h \in history : \A r \in {x \in reads : x.txn = h.txn} :
            ~\E g \in history : r.key \in g.keys /\ h.txn < g.commit /\ g.commit < h.commit
=============================================================================
