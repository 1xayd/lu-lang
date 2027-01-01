# Legacy Code

`legacy/assembler/` contains the original hand-written x86-64 assembler and
ELF64/PE64 helpers. It is not imported by the current `lucc` pipeline, which
lowers typed Lu to C and invokes the host C compiler. Kept for history and
possible future use; it is excluded from normal builds/tests by being an
independent, unreferenced package (`lu/legacy/assembler`).
