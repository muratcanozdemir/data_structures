--------------------------------- MODULE MC ---------------------------------
(* The sizes the model is checked at. *)
EXTENDS Commit

CONSTANTS k1, k2, a, b, t1, t2

MCHome == (k1 :> a) @@ (k2 :> b)

(* One shard has everything, and the other is spare: a split can then put a *)
(* key where a coordinator with an old map does not look.                   *)
MCSpare == (k1 :> a) @@ (k2 :> a)

Plan(writes, read) == [writes |-> writes, read |-> read]

(* To lose an update, or to skew: each reads one key or all, writes one. *)
MCSkew == {Plan({k1}, k2), Plan({k2}, "all")}

(* To commit half: both write both keys, or one. *)
MCWrites == {Plan({k1, k2}, "none"), Plan({k1}, k2)}
=============================================================================
