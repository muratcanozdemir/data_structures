// Package vm runs bytecode: instructions for a machine with a stack, to which a
// functional language can be compiled. A function value is a closure, the code
// with the values it uses from around it. A call that is the last thing its
// function does reuses the function's frame, so that a loop written as
// recursion runs in constant space. The stack is the machine's own, not Go's,
// so how deep a program may recurse is a setting and not a crash.
//
// The front end is infer's: see infer.Program.Compile.
package vm
