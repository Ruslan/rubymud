package luascript

import "testing"

func BenchmarkOnLineMatch(b *testing.B) {
	e := New(Options{})
	defer e.Close()
	e.Load([]Source{live("b", `local n = 0 createTrigger("^HP %1$", function(v) n = n + 1 end)`)})
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		e.OnLine("HP 42")
	}
}

func BenchmarkOnLineNoMatch(b *testing.B) {
	e := New(Options{})
	defer e.Close()
	e.Load([]Source{live("b", `createTrigger("^HP %1$", function(v) end)`)})
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		e.OnLine("A quiet test hall.")
	}
}
