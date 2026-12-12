; The n-th Fibonacci number, modulo 2^32.
; Input: r0 = n. Output: r0.
	li r1, 0        ; this number
	li r2, 1        ; the next
	li r3, 1
loop:
	jz r0, done
	add r4, r1, r2
	mov r1, r2
	mov r2, r4
	sub r0, r0, r3
	jmp loop
done:
	mov r0, r1
