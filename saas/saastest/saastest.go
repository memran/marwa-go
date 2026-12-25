// Package saastest helps to test products that are made with the SaaS kit.
package saastest

import (
	"context"
	"regexp"
	"sync"
	"testing"

	"github.com/memran/marwa-go/app"
	"github.com/memran/marwa-go/saas"
	"github.com/memran/marwa-go/saas/billing"
	"github.com/memran/marwa-go/saas/mail"
	"github.com/memran/marwa-go/testkit"
)

// Password is that of all users that SignUp creates.
const Password = "correct horse battery"

// Kit is an application with the SaaS kit, a database of its own and an outbox.
type Kit struct {
	*testkit.App
	t testing.TB

	mu   sync.Mutex
	sent []mail.Message
}

// Send implements mail.Sender.
func (k *Kit) Send(_ context.Context, m mail.Message) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.sent = append(k.sent, m)
	return nil
}

// New starts an application with the kit and further modules.
func New(t testing.TB, plans billing.Config, modules ...app.Module) *Kit {
	t.Helper()
	k := &Kit{t: t}
	k.App = testkit.New(t, map[string]string{"DATABASE_URL": testkit.Database(t), "WEBHOOKS_ALLOW_PRIVATE": "true"}, append(saas.Modules(saas.Config{Billing: plans, Sender: k}), modules...)...)
	return k
}

var token = regexp.MustCompile(`token=([\w-]+)`)

// Mail runs the jobs and returns the last mail to an address, and the token in
// its link.
func (k *Kit) Mail(to string) (m mail.Message, link string) {
	k.t.Helper()
	k.RunJobs()
	k.mu.Lock()
	defer k.mu.Unlock()
	for _, x := range k.sent {
		if x.To == to {
			m = x
		}
	}
	if m.To == "" {
		k.t.Fatalf("there is no mail to %s", to)
	}
	if f := token.FindStringSubmatch(m.Text); f != nil {
		link = f[1]
	}
	return m, link
}

// SignUp creates a user with an organization and signs in as its owner.
func (k *Kit) SignUp(email string) *testkit.Client {
	k.t.Helper()
	c := k.Client()
	c.Post("/api/v1/auth/register", map[string]string{"name": email, "email": email, "password": Password, "tenant": "Org of " + email}).Want(202)
	_, link := k.Mail(email)
	c.Post("/api/v1/auth/verify", map[string]string{"token": link}).Want(204)
	k.SignIn(c, email)
	return c
}

// SignIn signs a client in.
func (k *Kit) SignIn(c *testkit.Client, email string) {
	k.t.Helper()
	c.Post("/api/v1/auth/login", map[string]string{"email": email, "password": Password}).Want(200)
}

// Join invites somebody without an account to the organization of a client and
// signs in as them.
func (k *Kit) Join(by *testkit.Client, email, role string) *testkit.Client {
	k.t.Helper()
	by.Post("/api/v1/invitations", map[string]string{"email": email, "role": role}).Want(201)
	_, link := k.Mail(email)
	c := k.Client()
	c.Post("/api/v1/invitations/accept", map[string]string{"token": link, "name": email, "password": Password}).Want(204)
	k.SignIn(c, email)
	return c
}
