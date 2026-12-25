// Package mail sends email in the background. Without SMTP_HOST it writes
// messages to the log instead, which production refuses.
package mail

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/memran/marwa-go/app"
	"github.com/memran/marwa-go/database"
	"github.com/memran/marwa-go/queue"
)

// Message is a plain text email.
type Message struct {
	To, Subject, Text string
}

// Sender delivers a message at once.
type Sender interface {
	Send(ctx context.Context, m Message) error
}

// Config are the settings.
type Config struct {
	Host     string `env:"SMTP_HOST"`
	Port     string `env:"SMTP_PORT" default:"587" about:"465 is TLS from the start, others use STARTTLS"`
	User     string `env:"SMTP_USER"`
	Password string `env:"SMTP_PASSWORD" secret:"true"`
	From     string `env:"MAIL_FROM" default:"App <noreply@localhost>"`
	Log      bool   `env:"MAIL_LOG" about:"without a server, write mails to the log also in production"`
	Insecure bool   `env:"SMTP_INSECURE" about:"allow a server without TLS, for development"`
}

// Module sends mail.
type Module struct {
	// Sender replaces SMTP, for example by the API of a provider.
	Sender Sender
	queue  *queue.Queue
}

// New creates the module.
func New() *Module { return &Module{} }

func (*Module) Name() string { return "mail" }

const jobSend = "mail.send"

func (m *Module) Register(a *app.App) error {
	var c Config
	if err := a.LoadConfig(&c); err != nil {
		return err
	}
	if m.Sender == nil {
		if c.Host == "" && a.Config.Production() && !c.Log {
			return errors.New("SMTP_HOST is required in production, or MAIL_LOG=true")
		}
		if _, err := mail.ParseAddress(c.From); err != nil {
			return fmt.Errorf("MAIL_FROM: %w", err)
		}
		m.Sender = SMTP{c}
		if c.Host == "" {
			m.Sender = logged{a.Log}
		}
	}
	m.queue = a.Queue
	queue.Handle(a.Queue, jobSend, queue.Options{Concurrency: 4}, func(ctx context.Context, msg Message) error { return m.Sender.Send(ctx, msg) })
	app.Provide(a, m)
	return nil
}

// Logged reports whether mails only go to the log, because there is no server.
func (m *Module) Logged() bool {
	_, ok := m.Sender.(logged)
	return ok
}

// Send enqueues a message, as part of tx if it is not nil.
func (m *Module) Send(ctx context.Context, tx database.Tx, msg Message) error {
	if _, err := mail.ParseAddress(msg.To); err != nil {
		return fmt.Errorf("mail: %w", err)
	}
	return m.queue.EnqueueTx(ctx, tx, jobSend, msg)
}

type logged struct{ log *slog.Logger }

func (l logged) Send(ctx context.Context, m Message) error {
	l.log.InfoContext(ctx, "mail not sent, SMTP_HOST is not set", "to", m.To, "subject", m.Subject, "text", m.Text)
	return nil
}

// SMTP sends through a mail server.
type SMTP struct{ Config Config }

// compose writes a message. Line ends in the subject or the address cannot
// add headers.
func compose(from, to *mail.Address, m Message, now time.Time) []byte {
	var b bytes.Buffer
	_, domain, _ := strings.Cut(from.Address, "@")
	fmt.Fprintf(&b, "From: %s\r\nTo: %s\r\nSubject: %s\r\nDate: %s\r\nMessage-ID: <%s@%s>\r\n", from, to,
		mime.QEncoding.Encode("utf-8", strings.NewReplacer("\r", " ", "\n", " ").Replace(m.Subject)), now.Format(time.RFC1123Z), uuid.NewString(), domain)
	b.WriteString("MIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n")
	w := quotedprintable.NewWriter(&b)
	_, _ = w.Write([]byte(m.Text))
	_ = w.Close()
	return b.Bytes()
}

// Send implements Sender.
func (s SMTP) Send(ctx context.Context, m Message) error {
	c := s.Config
	from, err := mail.ParseAddress(c.From)
	if err != nil {
		return queue.Permanent(err)
	}
	to, err := mail.ParseAddress(m.To)
	if err != nil {
		return queue.Permanent(err)
	}
	conn, err := (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "tcp", net.JoinHostPort(c.Host, c.Port))
	if err != nil {
		return err
	}
	_ = conn.SetDeadline(time.Now().Add(45 * time.Second))
	secure := &tls.Config{ServerName: c.Host}
	if c.Port == "465" {
		conn = tls.Client(conn, secure)
	}
	client, err := smtp.NewClient(conn, c.Host)
	if err != nil {
		conn.Close()
		return err
	}
	defer client.Close()
	if c.Port != "465" {
		if ok, _ := client.Extension("STARTTLS"); ok {
			if err := client.StartTLS(secure); err != nil {
				return err
			}
		} else if !c.Insecure {
			return errors.New("mail: the server offers no TLS")
		}
	}
	if c.User != "" {
		if err := client.Auth(smtp.PlainAuth("", c.User, c.Password, c.Host)); err != nil {
			return err
		}
	}
	if err := client.Mail(from.Address); err != nil {
		return err
	}
	if err := client.Rcpt(to.Address); err != nil {
		return err
	}
	w, err := client.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(compose(from, to, m, time.Now())); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return client.Quit()
}
