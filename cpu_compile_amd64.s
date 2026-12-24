#include "textflag.h"

TEXT ·enterCompiled(SB), NOSPLIT, $0-56
	MOVQ entry+0(FP), AX
	MOVQ cpu+8(FP), BX
	MOVQ ram+16(FP), SI
	MOVQ table+24(FP), R9
	MOVQ code+32(FP), R10
	MOVQ steps+40(FP), R8
	CALL AX
	MOVQ R8, ret+48(FP)
	RET
