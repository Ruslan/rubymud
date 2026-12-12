package walkfixture

import (
	"bufio"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The trace names the prompt that ends each answer: the live E2E waits for
// exactly that line in mudhost's log as proof the answer was processed.
func TestServerTracesThePromptThatEndsEachAnswer(t *testing.T) {
	f, err := LoadFixture(filepath.Join("..", "..", "..", "..", "e2e", "fixtures", "walks", "small-loops.json"))
	if err != nil {
		t.Fatal(err)
	}
	tracePath := filepath.Join(t.TempDir(), "trace.jsonl")
	srv, err := Listen("127.0.0.1:0", tracePath, f, ServerOptions{ControlDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	conn, err := net.Dial("tcp", srv.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	reader := bufio.NewReader(conn)
	readPrompt := func() string {
		t.Helper()
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		text, err := reader.ReadString('\xf9')
		if err != nil {
			t.Fatal(err)
		}
		text = strings.TrimSuffix(text, "\xff\xf9")
		return strings.TrimRight(text[strings.LastIndex(text, "\n")+1:], " ")
	}
	readPrompt() // the start room on connect

	for _, command := range []string{f.Steps[0].Cmd, "scan", "look", "нечто"} {
		if _, err := conn.Write([]byte(command + "\n")); err != nil {
			t.Fatal(err)
		}
		written := readPrompt()
		data, err := os.ReadFile(tracePath)
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSpace(string(data)), "\n")
		var last TraceEntry
		if err := json.Unmarshal([]byte(lines[len(lines)-1]), &last); err != nil {
			t.Fatal(err)
		}
		if last.Command != command || last.Prompt == "" || last.Prompt != written {
			t.Fatalf("%q: traced prompt %q (command %q), written prompt %q", command, last.Prompt, last.Command, written)
		}
	}
}
