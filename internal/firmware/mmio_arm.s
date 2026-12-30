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
