// Package saas is the SaaS Starter Kit: what every product with customers
// needs before its own features.
//
//	app.Main(append(saas.Modules(saas.Config{Billing: plans}), notes.New())...)
package saas

import (
	"github.com/memran/marwa-go/app"
	"github.com/memran/marwa-go/saas/accounts"
	"github.com/memran/marwa-go/saas/audit"
	"github.com/memran/marwa-go/saas/billing"
	"github.com/memran/marwa-go/saas/mail"
	"github.com/memran/marwa-go/saas/webhooks"
)

// Config sets the kit up. The rest comes from the environment.
type Config struct {
	Billing billing.Config
	// Sender replaces SMTP; see package mail.
	Sender mail.Sender
}

// Modules returns the modules of the kit. To leave some out, list the others
// yourself; accounts needs audit and mail, and the rest needs accounts.
func Modules(c Config) []app.Module {
	m := mail.New()
	m.Sender = c.Sender
	return []app.Module{audit.New(), m, accounts.New(), billing.New(c.Billing), webhooks.New()}
}
