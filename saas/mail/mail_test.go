package mail

import (
	"bufio"
	"net"
	netmail "net/mail"
	"strings"
	"testing"
	"time"
)

func TestCompose(t *testing.T) {
	from, _ := netmail.ParseAddress("App <a@example.com>")
	to, _ := netmail.ParseAddress("b@example.com")
	b := string(compose(from, to, Message{Subject: "Grüße\r\nBcc: x@example.com", Text: "Zeile 1\nZeile ü\n"}, time.Now()))
	m, err := netmail.ReadMessage(strings.NewReader(b))
	if err != nil || m.Header.Get("Bcc") != "" || !strings.Contains(b, "Zeile =C3=BC") {
		t.Error(err, b)
	}
}

// serve plays a mail server without TLS and returns what it was told.
func serve(t *testing.T) (port string, got chan string) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	got = make(chan string, 1)
	go func() {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		say := func(s string) { _, _ = conn.Write([]byte(s + "\r\n")) }
		say("220 test")
		var all strings.Builder
		data := false
		for s := bufio.NewScanner(conn); s.Scan(); {
			line := s.Text()
			all.WriteString(line + "\n")
			switch {
			case data && line == ".":
				data = false
				say("250 ok")
			case data:
			case line == "DATA":
				data = true
				say("354 go on")
			case line == "QUIT":
				say("221 bye")
				got <- all.String()
				return
			default:
				say("250 ok")
			}
		}
	}()
	_, port, _ = net.SplitHostPort(l.Addr().String())
	return port, got
}

func TestSMTP(t *testing.T) {
	port, got := serve(t)
	c := Config{Host: "127.0.0.1", Port: port, From: "App <a@example.com>", Insecure: true}
	if err := (SMTP{c}).Send(t.Context(), Message{To: "b@example.com", Subject: "Hi", Text: "Hello"}); err != nil {
		t.Fatal(err)
	}
	if s := <-got; !strings.Contains(s, "RCPT TO:<b@example.com>") || !strings.Contains(s, "Subject: Hi") {
		t.Error(s)
	}
	c.Port, _ = serve(t)
	c.Insecure = false
	if err := (SMTP{c}).Send(t.Context(), Message{To: "b@example.com"}); err == nil || !strings.Contains(err.Error(), "TLS") {
		t.Error("mail went out without TLS:", err)
	}
}
