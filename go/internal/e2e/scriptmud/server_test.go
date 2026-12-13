package scriptmud

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"testing"
	"time"
)

func TestPushAndReceivedRoundTrip(t *testing.T) {
	server, err := Listen("127.0.0.1:0", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	control := fmt.Sprintf("http://%s", server.ControlAddr())

	if status := push(t, control, []string{"too early"}); status != http.StatusConflict {
		t.Fatalf("push without a client: status %d, want 409", status)
	}

	conn, err := net.Dial("tcp", server.GameAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	reader := bufio.NewReader(conn)
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	if line, _ := reader.ReadString('\n'); line != Greeting+"\r\n" {
		t.Fatalf("greeting %q", line)
	}

	if status := push(t, control, []string{"\x1b[31mred line\x1b[0m", "plain"}); status != http.StatusOK {
		t.Fatalf("push status %d", status)
	}
	for _, want := range []string{"\x1b[31mred line\x1b[0m\r\n", "plain\r\n"} {
		if line, _ := reader.ReadString('\n'); line != want {
			t.Fatalf("pushed line %q, want %q", line, want)
		}
	}

	// Telnet negotiation is dropped; spaces and the rest of the line are kept.
	if _, err := conn.Write([]byte("\xff\xfb\x01 say  hi \r\nsecond\n")); err != nil {
		t.Fatal(err)
	}
	var got []Received
	deadline := time.Now().Add(5 * time.Second)
	for len(got) < 2 && time.Now().Before(deadline) {
		got = received(t, control, 0)
		time.Sleep(10 * time.Millisecond)
	}
	want := []Received{{Sequence: 1, Connection: 1, Line: " say  hi "}, {Sequence: 2, Connection: 1, Line: "second"}}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("received %+v, want %+v", got, want)
	}
	if after := received(t, control, 1); len(after) != 1 || after[0].Line != "second" {
		t.Fatalf("received after 1: %+v", after)
	}
}

func TestListenRefusesNonLoopback(t *testing.T) {
	if _, err := Listen("0.0.0.0:0", "127.0.0.1:0"); err == nil {
		t.Fatal("game listener on 0.0.0.0 accepted")
	}
	if _, err := Listen("127.0.0.1:0", "0.0.0.0:0"); err == nil {
		t.Fatal("control listener on 0.0.0.0 accepted")
	}
}

func TestPushRefusesEmbeddedLineBreaks(t *testing.T) {
	server, err := Listen("127.0.0.1:0", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	if status := push(t, fmt.Sprintf("http://%s", server.ControlAddr()), []string{"a\r\nb"}); status != http.StatusBadRequest {
		t.Fatalf("status %d, want 400", status)
	}
}

func push(t *testing.T, control string, lines []string) int {
	t.Helper()
	body, _ := json.Marshal(map[string][]string{"lines": lines})
	response, err := http.Post(control+"/push", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	return response.StatusCode
}

func received(t *testing.T, control string, after int) []Received {
	t.Helper()
	response, err := http.Get(fmt.Sprintf("%s/received?after=%d", control, after))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var body struct {
		Received []Received `json:"received"`
	}
	if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	return body.Received
}
