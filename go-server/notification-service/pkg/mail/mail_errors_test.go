package mail

import (
	"bufio"
	"context"
	"net"
	"net/smtp"
	"strings"
	"testing"
	"time"
)

// scriptedSMTP accepts one connection. It answers each command with the reply in the script,
// or with a success reply. The keys are command verbs, "GREETING" and "END" (end of the data).
func scriptedSMTP(t *testing.T, script map[string]string) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { ln.Close() })

	replies := map[string]string{"GREETING": "220 fake", "EHLO": "250 fake", "DATA": "354 go ahead", "END": "250 queued", "QUIT": "221 bye"}
	for verb, reply := range script {
		replies[verb] = reply
	}
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		r := bufio.NewReader(conn)
		// A failed write ends the conversation, and the next read reports it.
		say := func(verb string) {
			reply, ok := replies[verb]
			if !ok {
				reply = "250 ok"
			}
			_, _ = conn.Write([]byte(reply + "\r\n"))
		}
		say("GREETING")
		inData := false
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			line = strings.TrimRight(line, "\r\n")
			if inData {
				if line == "." {
					inData = false
					say("END")
				}
				continue
			}
			verb, _, _ := strings.Cut(line, " ")
			say(verb)
			inData = verb == "DATA" && strings.HasPrefix(replies["DATA"], "354")
		}
	}()
	return ln.Addr().String()
}

func TestSendReportsTheStepThatTheServerRefused(t *testing.T) {
	withAuth := "250-fake\r\n250 AUTH PLAIN"
	withTLS := "250-fake\r\n250 STARTTLS"
	auth := smtp.PlainAuth("", "user", "secret", "127.0.0.1")

	tests := []struct {
		name   string
		script map[string]string
		auth   smtp.Auth
		want   string
	}{
		{"greeting", map[string]string{"GREETING": "554 go away"}, nil, "smtp handshake"},
		{"STARTTLS upgrade", map[string]string{"EHLO": withTLS, "STARTTLS": "454 not now"}, nil, "smtp starttls"},
		{"credentials", map[string]string{"EHLO": withAuth, "AUTH": "535 bad credentials"}, auth, "smtp auth"},
		{"sender", map[string]string{"MAIL": "550 no"}, nil, "smtp mail from"},
		{"recipient", map[string]string{"RCPT": "550 no such user"}, nil, "smtp rcpt"},
		{"data command", map[string]string{"DATA": "554 no"}, nil, "smtp data"},
		{"message body", map[string]string{"END": "552 too big"}, nil, "smtp finish data"},
		{"goodbye", map[string]string{"QUIT": "421 closing"}, nil, "421"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()

			err := Send(ctx, scriptedSMTP(t, tt.script), tt.auth, "from@example.com", []string{"to@example.com"}, []byte("x"))

			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("got %v, want an error with %q", err, tt.want)
			}
		})
	}
}

func TestSendAuthenticatesWhenTheServerOffersIt(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	addr := scriptedSMTP(t, map[string]string{"EHLO": "250-fake\r\n250 AUTH PLAIN", "AUTH": "235 welcome"})

	err := Send(ctx, addr, smtp.PlainAuth("", "user", "secret", "127.0.0.1"), "from@example.com", []string{"to@example.com"}, []byte("x"))

	if err != nil {
		t.Fatalf("send: %v", err)
	}
}

func TestSendReportsAServerThatCannotBeReached(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()
	ln.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	err = Send(ctx, addr, nil, "from@example.com", []string{"to@example.com"}, []byte("x"))

	if err == nil || !strings.Contains(err.Error(), "dial smtp server") {
		t.Fatalf("got %v", err)
	}
}
