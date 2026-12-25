package saas_test

import (
	"context"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/memran/marwa-go/app"
	"github.com/memran/marwa-go/config"
	"github.com/memran/marwa-go/database"
	"github.com/memran/marwa-go/router"
	"github.com/memran/marwa-go/saas"
	"github.com/memran/marwa-go/saas/accounts"
	"github.com/memran/marwa-go/saas/billing"
	"github.com/memran/marwa-go/saas/saastest"
	"github.com/memran/marwa-go/saas/webhooks"
	"github.com/memran/marwa-go/security"
	"github.com/memran/marwa-go/testkit"
)

type m = map[string]any

var plans = billing.Config{TrialPlan: "", GraceDays: 3, Plans: []billing.Plan{
	{ID: "free", Limits: map[string]int64{billing.Seats: 3, "messages": 5}},
	{ID: "pro", Price: 2900, Currency: "USD", Features: []string{"export"}, Limits: map[string]int64{billing.Seats: billing.Unlimited, "messages": billing.Unlimited}},
}}

const api = "/api/v1"

func code(t *testing.T, r *testkit.Response, status int, want string) {
	t.Helper()
	if got, _ := r.Want(status).Error(); got != want {
		t.Fatalf("got the code %s, want %s: %s", got, want, r.Body)
	}
}

func TestSignUpAndPasswords(t *testing.T) {
	t.Parallel()
	k := saastest.New(t, plans)
	c := k.Client()
	register := m{"name": "Ann", "email": "Ann@Example.com", "password": "first password 1", "tenant": "Ann & Co."}
	c.Post(api+"/auth/register", register).Want(202)
	login := func(password string) *testkit.Response {
		return c.Post(api+"/auth/login", m{"email": "ann@example.com ", "password": password})
	}
	code(t, login("first password 1"), 403, "email_unverified")
	code(t, login("wrong"), 401, "unauthorized")
	_, link := k.Mail("ann@example.com")
	c.Post(api+"/auth/verify", m{"token": link}).Want(204)
	c.Post(api+"/auth/verify", m{"token": link}).Want(400) // only once
	c.Get(api + "/auth/me").Want(401)
	var me accounts.Principal
	r := login("first password 1").Want(200).JSON(&me)
	if me.Role != accounts.Owner || me.Tenant != "Ann & Co." || !strings.Contains(r.Header.Get("Set-Cookie"), "HttpOnly") {
		t.Fatal(me, r.Header)
	}
	if strings.Contains(string(c.Get(api+"/auth/me").Want(200).Body), "hash") {
		t.Error("the answer has a hash")
	}

	// A known address gets the same answer, and nothing about the user changes.
	register["password"] = "stolen password 1"
	c.Post(api+"/auth/register", register).Want(202)
	if mail, _ := k.Mail("ann@example.com"); !strings.Contains(mail.Subject, "already") {
		t.Error(mail)
	}
	code(t, k.Client().Post(api+"/auth/login", m{"email": "ann@example.com", "password": "stolen password 1"}), 401, "unauthorized")

	// A forgotten password: the new one ends all sessions.
	other := k.Client()
	other.Post(api+"/auth/forgot", m{"email": "nobody@example.com"}).Want(202)
	other.Post(api+"/auth/forgot", m{"email": "ann@example.com"}).Want(202)
	_, link = k.Mail("ann@example.com")
	other.Post(api+"/auth/reset", m{"token": link, "password": "short"}).Want(422)
	other.Post(api+"/auth/reset", m{"token": link, "password": "second password"}).Want(204)
	c.Get(api + "/auth/me").Want(401)
	login("second password").Want(200)

	// Changing it ends the other sessions only.
	other.Post(api+"/auth/login", m{"email": "ann@example.com", "password": "second password"}).Want(200)
	c.Post(api+"/auth/password", m{"password": "wrong", "new": "third password 3"}).Want(422)
	c.Post(api+"/auth/password", m{"password": "second password", "new": "third password 3"}).Want(204)
	c.Get(api + "/auth/me").Want(200)
	other.Get(api + "/auth/me").Want(401)
	var list []accounts.Session
	c.Get(api + "/auth/sessions").Want(200).JSON(&list)
	if len(list) != 1 || !list[0].Current {
		t.Error(list)
	}
	c.Post(api+"/auth/logout", nil).Want(204)
	c.Get(api + "/auth/me").Want(401)

	// Guessing is stopped, even with the right password in the end.
	for range 12 {
		login("guess")
	}
	code(t, login("third password 3"), 429, "rate_limited")
}

func TestWhatPagesNeed(t *testing.T) {
	t.Parallel()
	k := saastest.New(t, plans)
	var settings struct {
		Registration bool `json:"registration"`
		MailLogged   bool `json:"mail_logged"`
	}
	k.Client().Get(api + "/auth/settings").Want(200).JSON(&settings)
	if !settings.Registration || settings.MailLogged {
		t.Error(settings)
	}
	c := k.SignUp("ann@example.com")
	c.Put(api+"/auth/me", m{"name": ""}).Want(422)
	c.Put(api+"/auth/me", m{"name": "Ann"}).Want(204)
	var me accounts.Principal
	c.Get(api + "/auth/me").Want(200).JSON(&me)
	if me.Name != "Ann" {
		t.Error(me)
	}
	k.Client().Put(api+"/auth/me", m{"name": "x"}).Want(401)
	if b := string(c.Get(api + "/billing").Want(200).Body); !strings.Contains(b, `"payments":false`) {
		t.Error(b)
	}
	path := api + "/admin/tenants/" + me.TenantID + "/subscription"
	c.Get(path).Want(404) // not for customers
	if _, err := k.DB.Exec(t.Context(), `UPDATE users SET is_staff = true`); err != nil {
		t.Fatal(err)
	}
	if b := string(c.Get(path).Want(200).Body); !strings.Contains(b, `"status":"none"`) {
		t.Error(b)
	}
	// Another organization is recorded in its own log only.
	var made accounts.Tenant
	c.Post(api+"/tenants", m{"name": "Second"}).Want(201).JSON(&made)
	if b := string(c.Get(api + "/audit-log").Want(200).Body); strings.Contains(b, "Second") {
		t.Error("the first organization sees the second", b)
	}
	c.Post(api+"/tenants/"+made.ID+"/switch", nil).Want(204)
	if b := string(c.Get(api + "/audit-log").Want(200).Body); !strings.Contains(b, "Second") {
		t.Error(b)
	}
}

func TestFirstAdministrator(t *testing.T) {
	t.Parallel()
	env := map[string]string{"APP_ENV": "test", "DATABASE_URL": testkit.Database(t), "STORAGE_DIR": t.TempDir(), "ADMIN_EMAIL": "Boss@example.com", "ADMIN_PASSWORD": "short"}
	boot := func() (string, error) {
		a, err := app.New(t.Context(), saas.Modules(saas.Config{Billing: plans}), app.WithEnv(config.Loader{Lookup: func(n string) (string, bool) { v, ok := env[n]; return v, ok }}))
		if err != nil {
			t.Fatal(err)
		}
		defer a.Close()
		if err := a.Boot(t.Context()); err != nil {
			return "", err
		}
		var staff string
		err = a.DB.QueryRow(t.Context(), `SELECT coalesce(string_agg(email, ' '), '') FROM users WHERE is_staff`).Scan(&staff)
		return staff, err
	}
	if _, err := boot(); err == nil {
		t.Error("accepted a short password")
	}
	env["ADMIN_PASSWORD"] = "correct horse battery"
	for _, email := range []string{"Boss@example.com", "other@example.com"} { // the second time, there is one
		env["ADMIN_EMAIL"] = email
		if staff, err := boot(); err != nil || staff != "boss@example.com" {
			t.Errorf("%s: %q %v", email, staff, err)
		}
	}
}

func TestTwoStep(t *testing.T) {
	t.Parallel()
	k := saastest.New(t, plans)
	c := k.SignUp("ann@example.com")
	var start struct{ Secret, Link string }
	c.Post(api+"/auth/two-step/start", m{"password": saastest.Password}).Want(200).JSON(&start)
	c.Post(api+"/auth/two-step/confirm", m{"code": "000000"}).Want(422)
	var codes struct {
		List []string `json:"recovery_codes"`
	}
	now := security.TOTP(start.Secret, time.Now())
	c.Post(api+"/auth/two-step/confirm", m{"code": now}).Want(200).JSON(&codes)
	if len(codes.List) != 10 {
		t.Fatal(codes)
	}
	login := func(code string) *testkit.Response {
		return k.Client().Post(api+"/auth/login", m{"email": "ann@example.com", "password": saastest.Password, "code": code})
	}
	code(t, login(""), 401, "code_required")
	code(t, login(now), 401, "code_wrong") // used before
	login(security.TOTP(start.Secret, time.Now().Add(30*time.Second))).Want(200)
	login(strings.ToLower(codes.List[0])).Want(200)
	code(t, login(codes.List[0]), 401, "code_wrong")
	for range 5 {
		login("123456")
	}
	code(t, login("123456"), 429, "rate_limited")
	login(codes.List[1]).Want(200) // still a way in
	c.Post(api+"/auth/two-step/stop", m{"password": saastest.Password, "code": codes.List[2]}).Want(204)
	login("").Want(200)
}

func TestRolesAndTenants(t *testing.T) {
	t.Parallel()
	k := saastest.New(t, plans)
	owner := k.SignUp("owner@example.com")
	admin := k.Join(owner, "admin@example.com", accounts.Admin)
	member := k.Join(owner, "member@example.com", accounts.Member)
	stranger := k.SignUp("stranger@example.com")

	// The free plan has 3 seats.
	code(t, owner.Post(api+"/invitations", m{"email": "x@example.com", "role": "member"}), 402, "plan_limit")

	ids := map[string]string{}
	var members []accounts.Membership
	member.Get(api + "/members").Want(200).JSON(&members)
	for _, x := range members {
		ids[strings.Split(x.Email, "@")[0]] = x.ID
	}
	if len(ids) != 3 {
		t.Fatal(members)
	}
	put := func(c *testkit.Client, who, role string) *testkit.Response {
		return c.Put(api+"/members/"+ids[who], m{"role": role})
	}
	put(member, "member", accounts.Admin).Want(403)
	put(admin, "admin", accounts.Owner).Want(403)
	put(admin, "owner", accounts.Member).Want(403)
	admin.Delete(api + "/members/" + ids["owner"]).Want(403)
	put(owner, "owner", accounts.Member).Want(409) // the last owner
	put(stranger, "member", accounts.Member).Want(404)
	put(admin, "member", "nonsense").Want(422)

	// Nobody hands out more than they have, also not by a role or a key.
	admin.Put(api+"/roles/boss", m{"permissions": []string{"billing.write"}}).Want(403)
	owner.Put(api+"/roles/boss", m{"permissions": []string{"billing.write", "members.read"}}).Want(200)
	admin.Put(api+"/roles/boss", m{"permissions": []string{}}).Want(403)
	put(admin, "member", "boss").Want(403)
	owner.Put(api+"/roles/admin", m{"permissions": []string{}}).Want(409)
	owner.Put(api+"/roles/x", m{"permissions": []string{"no.such"}}).Want(400)
	put(owner, "member", "boss").Want(204)
	member.Get(api + "/audit-log").Want(403)
	var me accounts.Principal
	member.Get(api + "/auth/me").Want(200).JSON(&me)
	if !me.May("billing.write") || me.May("members.write") {
		t.Error(me)
	}
	owner.Delete(api + "/roles/boss").Want(409)
	admin.Post(api+"/api-keys", m{"name": "k", "permissions": []string{"billing.write"}}).Want(403)

	// API keys.
	var key struct{ ID, Secret string }
	admin.Post(api+"/api-keys", m{"name": "ci", "permissions": []string{"members.read"}}).Want(201).JSON(&key)
	if strings.Contains(string(admin.Get(api+"/api-keys").Want(200).Body), key.Secret) {
		t.Error("the key is shown again")
	}
	robot := k.Client()
	robot.Token = key.Secret
	robot.Get(api + "/members").Want(200)
	robot.Get(api + "/audit-log").Want(403)
	robot.Get(api + "/auth/me").Want(403)
	stranger.Delete(api + "/api-keys/" + key.ID).Want(404)
	admin.Delete(api + "/api-keys/" + key.ID).Want(204)
	robot.Get(api + "/members").Want(401)

	// Removing somebody takes effect at once.
	admin.Delete(api + "/members/" + ids["member"]).Want(403) // has billing.write
	owner.Delete(api + "/members/" + ids["member"]).Want(204)
	member.Get(api + "/members").Want(403)

	// Somebody with an account has to sign in to accept.
	owner.Post(api+"/invitations", m{"email": "stranger@example.com", "role": "member"}).Want(201)
	_, link := k.Mail("stranger@example.com")
	code(t, k.Client().Post(api+"/invitations/accept", m{"token": link, "name": "x", "password": "another password"}), 401, "login_required")
	code(t, admin.Post(api+"/invitations/accept", m{"token": link}), 401, "login_required")
	stranger.Post(api+"/invitations/accept", m{"token": link}).Want(204)
	stranger.Post(api+"/invitations/accept", m{"token": link}).Want(400)
	var tenants []accounts.Tenant
	stranger.Get(api + "/tenants").Want(200).JSON(&tenants)
	if len(tenants) != 2 {
		t.Fatal(tenants)
	}
	for _, x := range tenants {
		if strings.Contains(x.Name, "owner@") {
			stranger.Post(api+"/tenants/"+x.ID+"/switch", nil).Want(204)
			k.Client().Post(api+"/tenants/"+x.ID+"/switch", nil).Want(401)
		}
	}
	stranger.Get(api + "/auth/me").Want(200).JSON(&me)
	if me.Role != accounts.Member {
		t.Error(me)
	}
	if log := string(owner.Get(api + "/audit-log").Want(200).Body); !strings.Contains(log, `"member.remove"`) || !strings.Contains(log, `"actor":"owner@example.com"`) {
		t.Error(log)
	}
	owner.Delete(api + "/members/not-an-id").Want(400)
}

func TestCrossSiteRequests(t *testing.T) {
	t.Parallel()
	k := saastest.New(t, plans)
	k.SignUp("ann@example.com")
	resp, err := http.Post(k.Server.URL+api+"/auth/login", "application/json", strings.NewReader(`{"email":"ann@example.com","password":"`+saastest.Password+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	for site, want := range map[string]int{"cross-site": 403, "same-origin": 204} {
		req, _ := http.NewRequest("POST", k.Server.URL+api+"/auth/logout", nil)
		req.AddCookie(resp.Cookies()[0])
		req.Header.Set("Sec-Fetch-Site", site)
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		if r.StatusCode != want {
			t.Errorf("%s: %d", site, r.StatusCode)
		}
	}
}

func TestBilling(t *testing.T) {
	t.Parallel()
	k := saastest.New(t, plans, extra{})
	c := k.SignUp("ann@example.com")
	var me accounts.Principal
	c.Get(api + "/auth/me").JSON(&me)
	b := app.Use[*billing.Module](k.App.App)

	// Many at a time cannot use more than the plan has.
	var ok atomic.Int32
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() {
			if k.DB.InTx(t.Context(), func(tx database.Tx) error { return b.Consume(t.Context(), tx, me.TenantID, "messages", 1) }) == nil {
				ok.Add(1)
			}
		})
	}
	wg.Wait()
	if ok.Load() != 5 {
		t.Errorf("%d of 5 messages", ok.Load())
	}
	code(t, c.Get("/export"), 402, "plan_limit")
	c.Post(api+"/billing/checkout", m{"plan": "pro"}).Want(409) // no provider
	c.Get(api + "/admin/tenants").Want(404)

	if _, err := k.DB.Exec(t.Context(), `UPDATE users SET is_staff = true`); err != nil {
		t.Fatal(err)
	}
	set := func(status string, end time.Duration) {
		t.Helper()
		c.Put(api+"/admin/tenants/"+me.TenantID+"/subscription", m{"plan": "pro", "status": status, "period_end": time.Now().Add(end)}).Want(204)
	}
	set("active", time.Hour)
	c.Get("/export").Want(200)
	var o struct {
		Status string
		Used   map[string]int64
	}
	expect := func(want string) {
		t.Helper()
		if err := k.Scheduler.RunNow(t.Context(), "billing.expire"); err != nil {
			t.Fatal(err)
		}
		c.Get(api + "/billing").Want(200).JSON(&o)
		if o.Status != want {
			t.Errorf("got %s, want %s", o.Status, want)
		}
	}
	expect("active")
	if o.Used["messages"] != 5 || o.Used["seats"] != 1 {
		t.Error(o)
	}
	set("active", -time.Hour)
	expect("past_due")
	c.Get("/export").Want(200) // the days of grace
	set("active", -4*24*time.Hour)
	expect("canceled")
	c.Get("/export").Want(402)
	set("active", time.Hour)
	c.Post(api+"/billing/cancel", nil).Want(204)
	expect("active") // until the end of the period

	c.Put(api+"/admin/tenants/"+me.TenantID+"/status", m{"status": "suspended"}).Want(200)
	c.Get(api + "/billing").Want(403)
}

// extra has a route for a feature.
type extra struct{}

func (extra) Name() string { return "extra" }
func (extra) Register(a *app.App) error {
	a.Router.Handle("GET /export", func(c *router.Context) error { return c.JSON(200, "data") }, accounts.Require("members.read"), billing.Require("export"))
	return nil
}

func TestTrial(t *testing.T) {
	t.Parallel()
	trial := plans
	trial.TrialPlan, trial.TrialDays = "pro", 14
	k := saastest.New(t, trial, extra{})
	c := k.SignUp("ann@example.com")
	c.Get("/export").Want(200)
	if _, err := k.DB.Exec(t.Context(), `UPDATE tenants SET created_at = now() - interval '15 days'`); err != nil {
		t.Fatal(err)
	}
	c.Get("/export").Want(402)
}

func TestWebhooks(t *testing.T) {
	t.Parallel()
	k := saastest.New(t, plans)
	c := k.SignUp("ann@example.com")
	other := k.SignUp("other@example.com")
	type got struct {
		header http.Header
		body   []byte
	}
	calls, status := make(chan got, 10), atomic.Int32{}
	status.Store(500)
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		calls <- got{r.Header, b}
		w.WriteHeader(int(status.Load()))
	}))
	defer receiver.Close()
	var hook struct{ ID, Secret string }
	c.Post(api+"/webhooks", m{"url": "ftp://x"}).Want(400)
	c.Post(api+"/webhooks", m{"url": receiver.URL, "events": []string{"member.joined"}}).Want(201).JSON(&hook)
	other.Post(api+"/webhooks", m{"url": receiver.URL + "/other"}).Want(201)
	k.Join(c, "bob@example.com", accounts.Member)
	k.RunJobs()
	g := <-calls
	id := g.header.Get("Webhook-Id")
	at, _ := strconv.ParseInt(g.header.Get("Webhook-Timestamp"), 10, 64)
	want, err := webhooks.Sign(hook.Secret, id, time.Unix(at, 0), g.body)
	if err != nil || g.header.Get("Webhook-Signature") != want || !strings.Contains(string(g.body), "bob@example.com") {
		t.Fatal(err, g.header, string(g.body))
	}
	if key, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(hook.Secret, "whsec_")); err != nil || len(key) != 32 {
		t.Error(err)
	}
	if len(calls) != 0 {
		t.Error("another organization got the event")
	}
	path := api + "/webhooks/" + hook.ID + "/deliveries"
	if b := string(c.Get(path).Want(200).Body); !strings.Contains(b, "500") {
		t.Error(b)
	}
	if b := string(other.Get(path).Want(200).Body); strings.Contains(b, "member") {
		t.Error("another organization sees the deliveries", b)
	}
	status.Store(204)
	if _, err := k.DB.Exec(t.Context(), `UPDATE marwa_jobs SET run_at = now()`); err != nil { // do not wait
		t.Fatal(err)
	}
	k.RunJobs()
	if g := <-calls; g.header.Get("Webhook-Id") != id {
		t.Error("the repetition has another ID")
	}
	if b := string(c.Get(path).Want(200).Body); !strings.Contains(b, `"attempts":2`) || strings.Contains(b, `"delivered_at":null`) {
		t.Error(b)
	}
}

type careless struct{ option router.Option }

func (careless) Name() string { return "careless" }
func (c careless) Register(a *app.App) error {
	a.Router.Handle("GET /secret", func(c *router.Context) error { return nil }, c.option)
	return nil
}

func TestRoutesNeedAccessOption(t *testing.T) {
	t.Parallel()
	env := map[string]string{"APP_ENV": "test", "DATABASE_URL": testkit.Database(t), "STORAGE_DIR": t.TempDir()}
	for want, option := range map[string]router.Option{"no access option": router.Summary("x"), "nobody defines": accounts.Require("typo")} {
		a, err := app.New(t.Context(), append(saas.Modules(saas.Config{Billing: plans}), careless{option}), app.WithEnv(config.Loader{Lookup: func(n string) (string, bool) { v, ok := env[n]; return v, ok }}))
		if err != nil {
			t.Fatal(err)
		}
		if err := a.Boot(context.Background()); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("got %v, want %s", err, want)
		}
		a.Close()
	}
}
