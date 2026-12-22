# Capstone: private information retrieval

A server has a database, and you want record 42 without it learning that you
did. Encrypting the request is no help if the server must read it to answer.
Downloading everything works, and is the thing to beat. `pir` does it two other
ways.

## Run it

From `capstone/`:

```sh
go test -race ./pir
go run ./cmd/pir
go run ./cmd/pir -records 256 -index 7
```

## Two servers

Give each of two servers, holding the same database and not talking to each
other, a set of records to XOR together. The first set is random. The second is
the same but for the wanted record. XOR the two answers, and all but that record
cancels:

```go
{{#include ../capstone/pir/xor.go:xor}}
```

Each server sees a uniformly random set, whatever is wanted. That needs no
assumption about what it can compute, only that the two do not compare notes.

## One server

With one server the set must be hidden from it, so it is sent
[encrypted](homomorphic_encryption.md): for each record a 1 or a 0, and the
server returns the sum of each record times its bit. Sending a bit for every
record would cost more than the database. Lay the records in a square instead,
and send one selector for the rows and one for the columns:

```go
{{#include ../capstone/pir/encrypted.go:query}}
```

The rows' selector gives, in each column, an encryption of the record in the
wanted row. Those are now ciphertexts, and multiplying them by the column's
encrypted selector would cost a multiplication of ciphertexts and most of the
noise budget. Cut into digits, though, a ciphertext is just some plaintexts:

```go
{{#include ../capstone/bfv/split.go:split}}
```

```go
{{#include ../capstone/pir/encrypted.go:answer}}
```

The client decrypts twice:

```go
{{#include ../capstone/pir/encrypted.go:recover}}
```

## What it costs

`go run ./cmd/pir`, on 64 records of 1 KiB, 64 KiB in all:

| | Sent | Received | Time | Trusts |
|---|---|---|---|---|
| download it all | – | 65536 B | – | nobody |
| two servers | 16 B | 2048 B | under 1 ms | that they do not collude |
| one server | 475 KB | 238 KB | about 0.6 s | learning with errors |

At this size the single server is a bad bargain: it moves far more than the
database. Its query grows with the **square root** of the number of records and
its answer not at all, so it wins only for large databases, here past some
thousands of records of this size. Note also that the server computes on every
record for every query, as it must.

## How it is checked

Every record of databases of several shapes is fetched both ways. The two-server
queries are counted over thousands of draws: each record is in each server's set
half the time, whichever is wanted. A test at the full parameters uses records
of all ones, which make the most noise.

## What is left out

* Nothing checks the answers. A server that lies gives a wrong record.
* Queries could be half the size (a seed in place of one polynomial), and
  answers far smaller (switching to a smaller modulus). Practical systems do
  both, and pack the selectors into one ciphertext.
* The database is not preprocessed, so each query reads all of it.
* The [encryption's parameters](homomorphic_encryption.md) are not secure.
