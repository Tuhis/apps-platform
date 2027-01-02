// The publisher: friends' agents publish apps through it. See ../README.md.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/Tuhis/apps-platform/publisher/internal/access"
	"github.com/Tuhis/apps-platform/publisher/internal/canary"
	"github.com/Tuhis/apps-platform/publisher/internal/check"
	"github.com/Tuhis/apps-platform/publisher/internal/publisher"
	"github.com/Tuhis/apps-platform/publisher/internal/registrar"
	"github.com/Tuhis/apps-platform/publisher/internal/relay"
)

// The release, which the image's build sets.
var version = "dev"

// Loopback: the admin commands have no login.
const adminListen = "127.0.0.1:9091"

func main() {
	if len(os.Args) == 2 && os.Args[1] == "canary-probe" {
		if err := probe(slog.New(slog.NewJSONHandler(os.Stdout, nil))); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "access-check" {
		if err := accessCheck(slog.New(slog.NewJSONHandler(os.Stdout, nil))); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "registrar" {
		if err := makeAccounts(slog.New(slog.NewJSONHandler(os.Stdout, nil))); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "relay" {
		if err := relayHomes(slog.New(slog.NewJSONHandler(os.Stdout, nil))); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "import" {
		if err := importOld(os.Args[2]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 {
		if err := admin(os.Args[1:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(log); err != nil {
		log.Error("stopping", "err", err)
		os.Exit(1)
	}
}

// importOld moves what a publisher from before Postgres kept in a directory.
func importOld(dir string) error {
	env, missing := settings()
	uri, data := env("DATABASE_URL"), env("DATA_DIR")
	if err := missing(); err != nil {
		return err
	}
	return publisher.Import(context.Background(), uri, data, dir, slog.New(slog.NewJSONHandler(os.Stdout, nil)))
}

// limitsPath is empty if the arguments make no sense.
func limitsPath(args []string) string {
	q := url.Values{}
	if args[0] == "--user" {
		if args = args[1:]; len(args) == 0 {
			return ""
		}
		q.Set("user", args[0])
	} else {
		q.Set("app", args[0])
	}
	for _, a := range args[1:] {
		q.Add("set", a)
	}
	return "/limits?" + q.Encode()
}

// command is the request that an admin command stands for. The path is empty if
// the arguments make no sense.
func command(args []string) (method, path string) {
	method = http.MethodPost
	switch {
	case len(args) == 2 && args[0] == "admin" && args[1] == "list":
		method, path = http.MethodGet, "/list"
	case len(args) == 2 && args[0] == "admin" && args[1] == "rebuild-all":
		path = "/rebuild-all"
	case len(args) == 2 && args[0] == "admin" && (args[1] == "secrets-adopt" || args[1] == "secrets-rekey"):
		path = "/" + args[1]
	case len(args) == 3 && args[0] == "admin" && args[1] == "secrets-retire":
		path = "/secrets-retire/" + url.PathEscape(args[2])
	case len(args) == 3 && args[0] == "admin" && (args[1] == "stop" || args[1] == "release" || args[1] == "delete"):
		path = "/" + args[1] + "/" + url.PathEscape(args[2])
	case len(args) == 2 && args[0] == "admin" && args[1] == "users":
		method, path = http.MethodGet, "/users"
	case len(args) == 2 && args[0] == "admin" && args[1] == "access-init":
		path = "/access-init"
	case len(args) == 2 && args[0] == "admin" && args[1] == "feedback":
		method, path = http.MethodGet, "/feedback"
	case len(args) == 3 && args[0] == "admin" && args[1] == "feedback-delete":
		path = "/feedback-delete/" + url.PathEscape(args[2])
	case len(args) == 2 && args[0] == "admin" && args[1] == "alarms":
		method, path = http.MethodGet, "/alarms"
	case len(args) == 2 && args[0] == "admin" && args[1] == "alarm-test":
		path = "/alarm-test"
	case len(args) == 3 && args[0] == "admin" && args[1] == "alarm-ack":
		path = "/alarm-ack/" + url.PathEscape(args[2])
	case len(args) == 4 && args[0] == "admin" && args[1] == "role":
		path = "/role/" + url.PathEscape(args[2]) + "/" + url.PathEscape(args[3])
	case len(args) == 3 && args[0] == "admin" && slices.Contains([]string{"resume", "hold", "unhold", "delete-person", "gone"}, args[1]):
		path = "/" + args[1] + "/" + url.PathEscape(args[2])
	case len(args) == 2 && args[0] == "admin" && (args[1] == "access-compare" || args[1] == "access-ask-all"):
		method, path = http.MethodGet, "/"+args[1]
	case len(args) == 2 && args[0] == "admin" && args[1] == "access-close-all":
		path = "/access-close-all"
	case len(args) == 2 && args[0] == "admin" && args[1] == "invites":
		method, path = http.MethodGet, "/invites"
	case len(args) == 3 && args[0] == "admin" && args[1] == "invite-end":
		path = "/invite-end/" + url.PathEscape(args[2])
	case len(args) == 2 && args[0] == "admin" && args[1] == "creator-links":
		method, path = http.MethodGet, "/creator-links"
	case len(args) == 3 && args[0] == "admin" && args[1] == "creator-link-end":
		path = "/creator-link-end/" + url.PathEscape(args[2])
	case len(args) == 2 && args[0] == "admin" && args[1] == "creator-invites":
		method, path = http.MethodGet, "/creator-invites"
	case len(args) == 2 && args[0] == "admin" && args[1] == "computers":
		method, path = http.MethodGet, "/computers"
	case len(args) == 4 && args[0] == "admin" && args[1] == "computers":
		path = "/computers/" + url.PathEscape(args[2]) + "/" + url.PathEscape(args[3])
	case len(args) == 3 && args[0] == "admin" && args[1] == "computer-cut-off":
		path = "/computer-cut-off/" + url.PathEscape(args[2])
	case len(args) == 4 && args[0] == "admin" && args[1] == "creator-invites":
		path = "/creator-invites/" + url.PathEscape(args[2]) + "/" + url.PathEscape(args[3])
	case len(args) == 3 && args[0] == "admin" && args[1] == "access":
		method, path = http.MethodGet, "/access/"+url.PathEscape(args[2])
	case (len(args) == 4 || len(args) == 5) && args[0] == "admin" && (args[1] == "access" || args[1] == "access-compare"):
		path = "/" + args[1]
		for _, a := range args[2:] {
			path += "/" + url.PathEscape(a)
		}
	case len(args) == 4 && args[0] == "admin" && args[1] == "operator":
		path = "/operator/" + url.PathEscape(args[2]) + "/" + url.PathEscape(args[3])
	case len(args) >= 3 && args[0] == "admin" && args[1] == "limits":
		path = limitsPath(args[2:])
	}
	return method, path
}

// admin passes a command on to the publisher that runs in the same pod.
func admin(args []string) error {
	method, path := command(args)
	if path == "" {
		return errors.New("usage: publisher admin list | stop <app> | release <app> | delete <app> | rebuild-all | secrets-adopt | secrets-rekey | secrets-retire <key ID> | users | role <username or ID> creator|viewer|none | operator <username or ID> on|off | resume|hold|unhold|delete-person|gone <username or ID> | access-init | feedback | feedback-delete <note> |\n" +
			"  access <app> [everyone | invited | add <who> | remove <who>] | access-compare [give <app> [<who>] | drop <app> [<who>]] | access-ask-all | access-close-all |\n" +
			"  invites | invite-end <app> | creator-links | creator-link-end <link> |\n" +
			"  creator-invites [<username or ID> <number>] |\n" +
			"  computers [<username or ID> <number>] | computer-cut-off <computer> |\n" +
			"  alarms | alarm-ack <alarm> | alarm-test |\n" +
			"  limits <app> [default | memory=<MB> cpu=<thousandths of a core> data=<MB>] |\n" +
			"  limits --user <username or ID> [default | memory=<MB> disk=<MB>]")
	}
	req, err := http.NewRequest(method, "http://"+adminListen+path, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, err := io.ReadAll(resp.Body)
		return errors.Join(errors.New(strings.TrimSpace(string(b))), err)
	}
	// As it comes: a rebuild takes a while.
	_, err = io.Copy(os.Stdout, resp.Body)
	return err
}

// probe is a program of its own that shares the image. It has none of the
// publisher's access.
func probe(log *slog.Logger) error {
	env, missing := settings()
	cfg := canary.Config{URL: env("CANARY_URL"), Issuer: env("ISSUER"), User: env("CANARY_USER"), PasswordFile: env("CANARY_PASSWORD_FILE"), Gateway: env("GATEWAY")}
	if cfg.NoRoleUser = os.Getenv("CANARY_NO_ROLE_USER"); cfg.NoRoleUser != "" { // once roles are enforced
		cfg.NoRolePasswordFile = env("CANARY_NO_ROLE_PASSWORD_FILE")
	}
	if cfg.UninvitedUser = os.Getenv("CANARY_UNINVITED_USER"); cfg.UninvitedUser != "" { // once the canary app is invite-only
		cfg.UninvitedPasswordFile = env("CANARY_UNINVITED_PASSWORD_FILE")
	}
	listen := env("METRICS_LISTEN")
	if err := missing(); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	p := canary.New(cfg, log)
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", p)
	failed := make(chan error, 1)
	go func() { failed <- publisher.Server(listen, mux).ListenAndServe() }()
	go p.Run(ctx)
	log.Info("probing", "version", version, "url", cfg.URL)
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
		return nil
	}
}

// accessCheck is a program of its own too. Opening apps must not depend on the
// publisher.
func accessCheck(log *slog.Logger) error {
	env, missing := settings()
	cfg := access.Config{URL: env("OPENFGA_URL"), KeyFile: env("OPENFGA_KEY_FILE")}
	domain, console := env("APPS_DOMAIN"), env("PUBLIC_URL")
	listen, status := env("LISTEN"), env("METRICS_LISTEN")
	if err := missing(); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	c := access.New(cfg, log)
	go c.Run(ctx)
	places := check.NewPlaces(strings.TrimSuffix(os.Getenv("RELAY_STATUS_URL"), "/"), log) // optional
	go places.Run(ctx)
	s := check.Server(listen, check.Handler(c, places, domain, console, log))
	failed := make(chan error, 2)
	go func() { failed <- s.ListenAndServe() }()
	go func() { failed <- publisher.Server(status, check.Status(c)).ListenAndServe() }()
	log.Info("answering", "version", version, "listen", listen)
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}
	end, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return s.Shutdown(end)
}

// relayHomes is a program of its own too: creators' computers connect to it from
// anywhere, so it has none of the publisher's access.
func relayHomes(log *slog.Logger) error {
	env, missing := settings()
	cfg := relay.Config{Domain: env("APPS_DOMAIN"), Address: env("RELAY_ADDRESS"), KeyFile: env("RELAY_KEY_FILE")}
	if u, err := url.Parse(cfg.Address); cfg.Address != "" && (err != nil || u.Host == "") {
		return errors.New("RELAY_ADDRESS must be an address with https://")
	}
	// Each has an address of its own, so that what may reach one can't reach the
	// others.
	computers, orders, visits, status := env("LISTEN"), env("ORDERS_LISTEN"), env("VISITS_LISTEN"), env("METRICS_LISTEN")
	if err := missing(); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	g := relay.New(cfg, log)
	defer g.Close()
	failed := make(chan error, 4)
	serve := func(addr string, h http.Handler) *http.Server {
		s := relay.Server(addr, h)
		go func() { failed <- s.ListenAndServe() }()
		return s
	}
	serve(computers, g.Computers())
	serve(orders, g.Publisher())
	v := serve(visits, g.Visits())
	serve(status, g.Status())
	log.Info("relaying", "version", version, "listen", computers)
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}
	// Short, as WebSockets wouldn't end, and computers should find the next copy.
	end, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	v.Shutdown(end)
	return nil
}

// makeAccounts is a program of its own because of its credential for the login,
// which the publisher must not have.
func makeAccounts(log *slog.Logger) error {
	env, missing := settings()
	cfg := registrar.Config{URL: env("KEYCLOAK_URL"), Realm: env("KEYCLOAK_REALM"), ClientID: env("KEYCLOAK_CLIENT_ID"), SecretFile: env("KEYCLOAK_CLIENT_SECRET_FILE"),
		Group: env("KEYCLOAK_GROUP"), KeyFile: env("REGISTRAR_KEY_FILE")}
	if cfg.KeysClient = os.Getenv("KEYCLOAK_KEYS_CLIENT_ID"); cfg.KeysClient != "" { // optional
		cfg.KeysReturn = env("PUBLIC_URL") + publisher.KeysReturn
	}
	if cfg.PeopleClient = os.Getenv("KEYCLOAK_PEOPLE_CLIENT_ID"); cfg.PeopleClient != "" { // optional
		cfg.PeopleSecretFile = env("KEYCLOAK_PEOPLE_CLIENT_SECRET_FILE")
	}
	// Optional. The login has an address of its own here, so that it can give no
	// orders, and the publisher can't redeem what it was given.
	login := ""
	if cfg.VouchKeyFile = os.Getenv("VOUCH_KEY_FILE"); cfg.VouchKeyFile != "" {
		env("KEYCLOAK_PEOPLE_CLIENT_ID") // it looks first whether a name is in use
		cfg.VouchSecretFile, cfg.VouchIssuer, login = env("VOUCH_SECRET_FILE"), env("PUBLIC_URL"), env("VOUCH_LISTEN")
	}
	listen, status := env("LISTEN"), env("METRICS_LISTEN")
	if err := missing(); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	g := registrar.New(cfg, log)
	go g.Run(ctx)
	s := registrar.Server(listen, g.Handler())
	failed := make(chan error, 3)
	if login != "" {
		go func() { failed <- registrar.Server(login, g.LoginHandler()).ListenAndServe() }()
	}
	go func() { failed <- s.ListenAndServe() }()
	go func() { failed <- publisher.Server(status, g.Status()).ListenAndServe() }()
	log.Info("answering", "version", version, "listen", listen)
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}
	// Longer than an order takes, so that none is cut off with its answer lost.
	end, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return s.Shutdown(end)
}

// settings reads the environment, and says at the end what wasn't there.
func settings() (env func(string) string, missing func() error) {
	var names []string
	env = func(name string) string {
		v := strings.TrimSuffix(os.Getenv(name), "/")
		if v == "" {
			names = append(names, name)
		}
		return v
	}
	return env, func() error {
		if names != nil {
			return fmt.Errorf("not set: %s", strings.Join(names, ", "))
		}
		return nil
	}
}

// onOrOff reads an optional setting. One that is wrong must not look like off.
func onOrOff(name string) (bool, error) {
	switch v := os.Getenv(name); v {
	case "on":
		return true, nil
	case "", "off":
		return false, nil
	default:
		return false, fmt.Errorf("%s must be on or off, not %q", name, v)
	}
}

func run(log *slog.Logger) error {
	env, missing := settings()
	cfg := publisher.Config{
		Name:      env("NAME"),
		PublicURL: env("PUBLIC_URL"), Issuer: env("ISSUER"), Scope: env("SCOPE"), AppsDomain: env("APPS_DOMAIN"), DataDir: env("DATA_DIR"), DatabaseURL: env("DATABASE_URL"),
		NtfyURL: env("NTFY_URL"), NtfyTokenFile: env("NTFY_TOKEN_FILE"),
		Access:    access.Config{URL: env("OPENFGA_URL"), KeyFile: env("OPENFGA_KEY_FILE")},
		WorkerURL: env("WORKER_URL"), WorkerCert: env("WORKER_CERT"), WorkerKey: env("WORKER_KEY"), WorkerCA: env("WORKER_CA"),
	}
	cfg.InviteKeyFile = os.Getenv("INVITE_KEY_FILE") // optional, as are the next
	if cfg.RegistrarURL = strings.TrimSuffix(os.Getenv("REGISTRAR_URL"), "/"); cfg.RegistrarURL != "" {
		cfg.RegistrarKeyFile = env("REGISTRAR_KEY_FILE")
	}
	if cfg.JoinClient = os.Getenv("JOIN_CLIENT_ID"); cfg.JoinClient != "" {
		cfg.JoinProvider = env("JOIN_PROVIDER")
	}
	var err error
	if cfg.PeopleFromLogin, err = onOrOff("PEOPLE_FROM_LOGIN"); err != nil { // needs the registrar
		return err
	}
	if cfg.CheckedEmailsOnly, err = onOrOff("CHECKED_EMAILS_ONLY"); err != nil {
		return err
	}
	cfg.LogsURL = strings.TrimSuffix(os.Getenv("LOGS_URL"), "/") // optional
	cfg.SecretsPublicKey = os.Getenv("SECRETS_PUBLIC_KEY")       // optional
	cfg.AccountClient = os.Getenv("ACCOUNT_CLIENT_ID")           // optional
	cfg.KeysClient = os.Getenv("ACCOUNT_KEYS_CLIENT_ID")         // optional, and needs the registrar
	// Optional, and without it nobody can connect a computer.
	if cfg.RelayURL = strings.TrimSuffix(os.Getenv("RELAY_URL"), "/"); cfg.RelayURL != "" {
		cfg.RelayKeyFile, cfg.RelayAddress, cfg.OrdersKeyFile = env("RELAY_KEY_FILE"), env("RELAY_ADDRESS"), env("ORDERS_KEY_FILE")
	}
	listen, metrics := env("LISTEN"), env("METRICS_LISTEN")
	if err := missing(); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	p, err := publisher.New(cfg, log)
	if err != nil {
		return err
	}
	defer p.Close()
	go p.WatchAccess(ctx)
	led := make(chan struct{})
	go func() {
		defer close(led)
		p.Lead(ctx, p.Follow, p.Housekeep, p.Notify, p.Watch, p.SendSecrets, p.CollectLogs, p.Measure, p.KeepAccess, p.WatchAlarms, p.Drill, p.KeepJoins, p.TendHomes, p.FollowLogin, p.KeepRelay)
	}()

	s := publisher.Server(listen, p.Handler())
	failed := make(chan error, 3)
	go func() { failed <- s.ListenAndServe() }()
	go func() { failed <- publisher.Server(metrics, p.MetricsHandler()).ListenAndServe() }()
	go func() { failed <- publisher.Server(adminListen, p.AdminHandler()).ListenAndServe() }()
	log.Info("serving", "version", version, "listen", listen)
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}
	// Another copy leads from here on. Give requests the time that a deploy call
	// may take; long uploads are cut off.
	<-led
	end, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := s.Shutdown(end); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Warn("requests cut off", "err", err)
	}
	return nil
}
