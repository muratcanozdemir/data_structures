# Capstone: computing on encrypted numbers

Hand a server your numbers encrypted, have it add and multiply them without the
key, and decrypt the result. That is **homomorphic encryption**. `bfv` is the
scheme of Brakerski and of Fan and Vercauteren (2012).

It differs from [secret sharing](secret_sharing.md) in who is trusted: there is
one server, which may be curious, and no others it must not collude with. The
price is computation, and a limit on how much can be done.

## Run it

From `capstone/`:

```sh
go test -race ./bfv
go run ./cmd/bfv
go run ./cmd/bfv -x 3,4 -y 10,20
```

## Noisy equations

Take a secret `s`, random `a`, and small random `e`. From `(b, a)` with
`b + a·s = e`, finding `s` seems to be hard: this is **learning with errors**
(Regev, 2005), here over polynomials modulo `x^n+1`. So `b` hides whatever is
added to it:

```go
{{#include ../capstone/bfv/bfv.go:keys}}
```

A message `m`, a number modulo `t`, is placed high up, as `m·q/t`, where the
noise does not reach. Decryption rounds it off again:

```go
{{#include ../capstone/bfv/bfv.go:encrypt}}
```

## Adding and multiplying

Ciphertexts add part by part, and so do their messages, and their noise:

```go
{{#include ../capstone/bfv/bfv.go:add}}
```

A ciphertext is a polynomial in `s`, so two of them multiply to one with three
terms:

```go
{{#include ../capstone/bfv/bfv.go:multiply}}
```

The third term is then traded back for two, using encryptions of `s²` that the
key holder published:

```go
{{#include ../capstone/bfv/bfv.go:relinearize}}
```

## Noise

Every operation adds noise, a multiplication by far the most. When it reaches
`q/2t` the message is lost. The **noise budget** says how many bits are left:

```go
{{#include ../capstone/bfv/bfv.go:budget}}
```

With the default parameters:

| Ciphertext | Budget left |
|---|---|
| fresh | 31 bits |
| times a known plaintext | 12 bits |
| times another ciphertext | 5 or 6 bits |
| multiplied twice | none |

Schemes used in earnest take larger parameters, or refresh the noise
(bootstrapping), which is what makes encryption *fully* homomorphic.

## 2048 numbers at once

If `t` is a prime with `2n` dividing `t-1`, a polynomial modulo `x^n+1` is the
same thing as its `n` values at the roots. One ciphertext then holds 2048
numbers, and one operation works on all of them:

```go
{{#include ../capstone/bfv/bfv.go:batch}}
```

## Multiplying polynomials

The same transform, over the prime field of the [STARK](stark.md), multiplies
polynomials in `n log n` steps instead of `n²`:

```go
{{#include ../capstone/bfv/ring.go:ntt}}
```

The scaling in a multiplication needs the exact integers, up to 127 bits, and
the field holds 64. So each coefficient is cut into three 20-bit limbs, the
limbs are multiplied, and the results put together:

```go
{{#include ../capstone/bfv/ring.go:product}}
```

## How it is checked

The exact product is compared with `math/big` and the schoolbook definition,
with the largest coefficients included. Every operation is applied to random
numbers and decrypted. Multiplying again and again must use up budget each time
and stay right while any is left.

## What is left out

* **The parameters are not secure.** A 58-bit modulus is more than the 54 bits
  the homomorphic encryption standard allows for 128-bit security at this size.
* No bootstrapping, no modulus switching, and no rotation of the slots.
* Decryption takes time that depends on the secret.
* CKKS, the sibling of this scheme for approximate real numbers, is not built.
* Nothing shows that the server computed what it was asked to.
