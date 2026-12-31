//go:build tamago

#include "textflag.h"

// Volatile 32-bit I/O. Use the ARM1176 CP15 data memory barrier across
// peripheral boundaries (GPIO, USB and timer) and between DMA and the CPU.
TEXT ·read32(SB),NOSPLIT,$0-8
	MOVW addr+0(FP), R0
	MOVW (R0), R1
	MCR 15, 0, R0, C7, C10, 5
	MOVW R1, ret+4(FP)
	RET

TEXT ·write32(SB),NOSPLIT,$0-8
	MOVW addr+0(FP), R0
	MOVW value+4(FP), R1
	MCR 15, 0, R0, C7, C10, 5
	MOVW R1, (R0)
	RET

// ARMv6 defaults to legacy subpage permissions. TamaGo builds extended
// small-page descriptors, so select that format before enabling the MMU.
TEXT ·extendedPages(SB),NOSPLIT,$0-0
	MRC 15, 0, R0, C1, C0, 0
	ORR $(1<<23), R0
	MCR 15, 0, R0, C1, C0, 0
	MCR 15, 0, R0, C7, C5, 4
	RET

// The new flat image overwrites the running kernel, page tables and stack.
// Copy a position-independent loop to uncached low RAM below 0x8000.
// The heap buffer starts above 0x8000, so a forward copy is safe even if
// the regions overlap. No stack, literal pool or Go calls after handoff.
TEXT ·chainload(SB),NOSPLIT|NOFRAME,$0-8
	MOVW src+0(FP), R0
	MOVW size+4(FP), R1
	MOVW $0x8000, R2
	MOVW R2, R3
	MOVW $·relocate(SB), R4
	MOVW $0x4000, R5
	MOVW R5, R6
	MOVW $64, R7
copyloop:
	MOVW.P 4(R4), R8
	MOVW.P R8, 4(R5)
	SUB.S $4, R7
	BNE copyloop
	WORD $0xf10c00c0 // CPSID if
	MOVW $0, R7
	MCR 15, 0, R7, C7, C14, 0 // ARM1176 clean and invalidate D-cache
	MCR 15, 0, R7, C7, C10, 4 // drain write buffer
	MRC 15, 0, R8, C1, C0, 0
	BIC $1<<12, R8
	BIC $1<<11, R8
	BIC $5, R8
	MCR 15, 0, R8, C1, C0, 0 // disable caches, prediction and MMU
	MCR 15, 0, R7, C7, C5, 0
	MCR 15, 0, R7, C8, C7, 0
	MCR 15, 0, R7, C7, C5, 4
	MOVW R6, R15

// Must fit within the 64 bytes copied by chainload.
TEXT ·relocate(SB),NOSPLIT|NOFRAME,$0
move:
	MOVW.P 4(R0), R4
	MOVW.P R4, 4(R2)
	SUB.S $4, R1
	BNE move
	MCR 15, 0, R7, C7, C10, 4
	MCR 15, 0, R7, C7, C5, 0
	MCR 15, 0, R7, C7, C5, 4
	MOVW R3, R15
