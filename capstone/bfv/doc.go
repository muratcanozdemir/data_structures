// Package bfv is the homomorphic encryption of Brakerski and of Fan and
// Vercauteren (2012): numbers are encrypted so that whoever holds only the
// ciphertexts can add and multiply them, and get the encryption of the sum or
// the product. It rests on the learning-with-errors problem over polynomials.
//
// It is a toy. Its parameters are chosen to be quick, not safe, decryption
// takes time that depends on the secret, and nothing checks what comes in.
package bfv
