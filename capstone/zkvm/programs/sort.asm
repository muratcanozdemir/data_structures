; The smallest, middle and largest of some numbers, without showing the rest.
; Input: r0 = how many, at least one. Secrets: the numbers.
; Outputs: r0, r1, r2.
outputs 3
	li r7, 1
	li r1, 0            ; i
read:                       ; insertion sort: the next number sinks into place
	secret r2
	mov r3, r1          ; j
sink:
	jz r3, place
	sub r4, r3, r7
	load r5, r4         ; the one below
	lt r6, r2, r5
	jz r6, place
	store r3, r5        ; moves up
	mov r3, r4
	jmp sink
place:
	store r3, r2
	add r1, r1, r7
	lt r6, r1, r0
	jnz r6, read

	sub r4, r0, r7
	load r2, r4         ; the largest
	li r4, 0
	load r1, r4         ; the smallest
	li r5, 0            ; half of r0 - 1, rounded down: count up and down
	sub r6, r0, r7      ; until the two meet
middle:
	lt r3, r5, r6
	jz r3, found
	sub r6, r6, r7
	lt r3, r5, r6
	jz r3, found
	add r5, r5, r7
	jmp middle
found:
	mov r0, r1
	load r1, r5
