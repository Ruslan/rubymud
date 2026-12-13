package vm

import "fmt"

// ProcessInputDetailedProtected is ProcessInputDetailed for a line from an
// agent: #variable, #unvariable, #math and #strop refuse to change a variable
// protected reports (the variable of a death trap's safety condition, which
// only the player may change), anywhere in the line, aliases included. It
// returns the names it refused. protected nil protects nothing.
func (v *VM) ProcessInputDetailedProtected(input string, protected func(string) bool) ([]Result, []string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.ensureFresh()
	v.protectedVar = protected
	v.refusedVars = nil
	defer func() {
		v.protectedVar = nil
		v.refusedVars = nil
	}()
	results := v.evalLine(input, 0, nil)
	return results, append([]string(nil), v.refusedVars...)
}

// refuseProtectedVar answers a write to a protected variable with an error
// result instead of the write. Caller holds mu.
func (v *VM) refuseProtectedVar(cmd, name string, depth int) ([]Result, bool) {
	if v.protectedVar == nil || !v.protectedVar(name) {
		return nil, false
	}
	v.refusedVars = append(v.refusedVars, name)
	return errorResults([]string{fmt.Sprintf("#%s {%s}: not changed — a death trap's safety condition reads this variable, and only the player may change it", cmd, name)}, depth), true
}
