; "I know two factors of N", without saying which.
; Input: r0 = N. Secrets: the factors. Output: r0 = 1 if they are factors.
	secret r1
	secret r2
	; Both below 65536, so that the product cannot wrap round to N.
	li r3, 65536
	lt r4, r1, r3
	lt r5, r2, r3
	mul r4, r4, r5      ; "and", for numbers that are 0 or 1
	; Neither is 1, or anyone could answer.
	li r3, 1
	lt r5, r3, r1
	mul r4, r4, r5
	lt r5, r3, r2
	mul r4, r4, r5
	mul r5, r1, r2
	eq r5, r5, r0
	mul r0, r4, r5
