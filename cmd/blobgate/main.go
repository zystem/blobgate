// blobgate: the storage module of CiNim. A Deployment with no volume: every setting is in rqlite and in the environment (see docs/configuration.md).
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/zystem/blobgate/internal/api"
	"github.com/zystem/blobgate/internal/auth"
	"github.com/zystem/blobgate/internal/backup"
	"github.com/zystem/blobgate/internal/db"
	"github.com/zystem/blobgate/internal/envfile"
	"github.com/zystem/blobgate/internal/maint"
	"github.com/zystem/blobgate/internal/metrics"
	"github.com/zystem/blobgate/internal/rq"
	"github.com/zystem/blobgate/internal/space"
	"github.com/zystem/blobgate/internal/store"
	"github.com/zystem/blobgate/internal/tlsutil"
)

// version is set at build time (-ldflags "-X main.version=1.2.3"); "dev" is a build that was not made for a release.
var version = "dev"

// commit is the commit the release was built from (-ldflags "-X main.commit=<sha>"); "unknown" is a build that was not made for a release. It is written by the build, not by the version control stamp
// of the go tool (the builds use -buildvcs=false: that stamp says "modified" for any file the build itself leaves in the folder, and the build of the image has no .git at all).
var commit = "unknown"

// versionText is what `blobgate version` prints: the first line is the version, as it always was.
func versionText() string { return "blobgate " + version + "\ncommit " + commit }

func fatal(msg string) {
	fmt.Fprintln(os.Stderr, "storage: "+msg)
	os.Exit(2)
}

// secretEnv is a setting that holds a secret: its value, or the file named by NAME_FILE (internal/envfile).
func secretEnv(name string) string {
	v, err := envfile.Get(name)
	if err != nil {
		fatal(err.Error())
	}
	return v
}

func envInt(name string, def int64) int64 {
	if v := envfile.Lookup(name); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			fatal(name + " is not a number")
		}
		return n
	}
	return def
}

func main() {
	// blocks of up to 8 MiB are held while they are read and sealed, so the heap is mostly short-lived buffers: collect when it has grown a quarter, not a whole (GOGC overrides this)
	if os.Getenv("GOGC") == "" {
		debug.SetGCPercent(25)
	}
	if code, done := subcommand(os.Args[1:]); done {
		if code >= 0 {
			os.Exit(code)
		}
		return
	}
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	url := envfile.Lookup("BLOBGATE_RQLITE_URL")
	if url == "" {
		fatal("BLOBGATE_RQLITE_URL is not set")
	}
	secrets := tenantSecrets()
	admin := secretEnv("BLOBGATE_ADMIN_TOKEN")
	if len(admin) < 16 {
		fatal("BLOBGATE_ADMIN_TOKEN is shorter than 16 characters")
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	// what seals the secrets of the stores (a key of the program, or hsmgate); hsmgate may come up after the module does, as the database may (two minutes)
	sealer, err := sealerWait(ctx, func(msg string, args ...any) { log.Warn(msg, args...) })
	if err != nil {
		fatal(err.Error())
	}

	if h := envfile.Lookup("BLOBGATE_FULL_HINT"); h != "" {
		space.Hint = h
	}
	c := rq.New(url)
	// a database that is new is filled from the newest backup, when the module is told to (BLOBGATE_RESTORE_ON_EMPTY=1), before it makes its own tables
	if envfile.Lookup("BLOBGATE_RESTORE_ON_EMPTY") == "1" {
		restoreIfEmpty(ctx, url, log)
	}
	migrateWait(ctx, c)
	reg := store.NewRegistryWith(c, sealer)
	metrics.RegisterDB(c, 15*time.Second)
	sec := func(name string, def int64) time.Duration { return time.Duration(envInt(name, def)) * time.Second }
	if v := envInt("BLOBGATE_NODE_TIMEOUT_SECONDS", 30); v > 0 {
		store.SetNodeTimeout(time.Duration(v) * time.Second)
	}
	if v := envInt("BLOBGATE_NODE_RETRIES", 3); v > 0 {
		store.NodeRetries = int(v)
	}
	srv := api.New(api.Config{ShardSecrets: secrets, AdminToken: admin, Reserve: envInt("BLOBGATE_RESERVE_BYTES", 0), MaxObject: envInt("BLOBGATE_MAX_OBJECT_BYTES", 0),
		MaxReads: int(envInt("BLOBGATE_THREADS", 0)), MaxHeld: int(envInt("BLOBGATE_HELD_BLOCKS", 0)), MaxHeldTenant: int(envInt("BLOBGATE_HELD_BLOCKS_PER_TENANT", 0)), ClientIdle: sec("BLOBGATE_CLIENT_IDLE_SECONDS", 0), AuthFailures: int(envInt("BLOBGATE_AUTH_FAILURES_PER_MINUTE", 60)), UploadTTL: sec("BLOBGATE_UPLOAD_TTL_SECONDS", 24*3600)}, c, reg, log)
	host, _ := os.Hostname()
	worker := maint.New(maint.Config{HolderID: fmt.Sprintf("%s-%d", host, os.Getpid()), RepairEvery: sec("BLOBGATE_REPAIR_SECONDS", 60), LeaseFor: sec("BLOBGATE_LEASE_SECONDS", 120), CheckEvery: sec("BLOBGATE_CHECK_SECONDS", 600),
		RetryBase: sec("BLOBGATE_REPAIR_RETRY_SECONDS", 30), UploadTTL: sec("BLOBGATE_UPLOAD_TTL_SECONDS", 24*3600), Deep: envInt("BLOBGATE_DEEP_CHECK", 0) == 1,
		DeepBytesPS: envInt("BLOBGATE_DEEP_CHECK_BYTES_PER_SECOND", 0), Log: log}, c, reg)
	var bg sync.WaitGroup
	bg.Add(1)
	go func() { defer bg.Done(); worker.Run(ctx) }()
	if every := sec("BLOBGATE_BACKUP_SECONDS", 0); every > 0 {
		bg.Add(1)
		go func() { defer bg.Done(); backupLoop(ctx, worker, url, every, log) }()
	}

	// the probe of the nodes for /status (every node is asked whether it answers; 0: not asked, every node is "unknown")
	if every := sec("BLOBGATE_PROBE_SECONDS", 10); every > 0 {
		bg.Add(1)
		go func() { defer bg.Done(); srv.RunProbes(ctx, every) }()
	}

	port := envInt("BLOBGATE_PORT", 18090)
	servers, errc := listen(srv, port)
	keys := make([]string, 0, len(secrets))
	for k := range secrets {
		keys = append(keys, k)
	}
	fmt.Println("blobgate", version, "serving tenants", strings.Join(keys, ","), "on port", port)
	select {
	case <-ctx.Done():
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			fatal(err.Error())
		}
	}
	// the requests that are going on are finished first
	shut, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for _, s := range servers {
		_ = s.Shutdown(shut)
	}
	bg.Wait() // the worker lets go of its lease when ctx ends
}

// subcommand runs `blobgate <command> ...`. done is false when args name no command (the module is to be served); code is the exit code of a command, or -1 for one that ends with a normal return.
func subcommand(args []string) (code int, done bool) {
	if len(args) == 0 {
		return 0, false
	}
	switch args[0] {
	case "validate":
		return validate(args[1:]), true
	case "version", "-v", "--version":
		fmt.Println(versionText())
		return -1, true
	case "token":
		return tokenCommand(args[1:]), true
	case "s3-key":
		return s3KeyCommand(args[1:]), true
	case "stores":
		return storesCommand(args[1:]), true
	case "seal-key":
		return sealKeyCommand(args[1:]), true
	case "backup-key":
		return backupKeyCommand(args[1:]), true
	case "backup-nodes":
		return backupNodesCommand(args[1:]), true
	case "backup", "backups", "verify", "restore":
		return backupCommand(args[0], args[1:]), true
	case "-h", "--help", "help":
		fmt.Println(validateUsage + "\n\n" + backupUsage + "\n\n" + backupNodesUsage + "\n\n" + backupKeyUsage + "\n\n" + sealKeyUsage + "\n\n" + storesUsage + "\n\n" + tokenUsage + "\n\n" + s3KeyUsage)
		return -1, true
	}
	return 0, false
}

// tenantSecrets reads the tenants that are served (BLOBGATE_TENANTS, or the one of BLOBGATE_TOKEN) and stops the program when none is served or one is not valid.
func tenantSecrets() map[string]string {
	secrets := map[string]string{}
	for _, pair := range strings.Split(secretEnv("BLOBGATE_TENANTS"), ";") {
		if strings.TrimSpace(pair) == "" {
			continue
		}
		k, v, ok := strings.Cut(pair, "=")
		if !ok || strings.TrimSpace(k) == "" {
			fatal("BLOBGATE_TENANTS is <tenant>=<secret>;<tenant>=<secret>")
		}
		secrets[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}
	if t := secretEnv("BLOBGATE_TOKEN"); len(secrets) == 0 && t != "" {
		shard := envfile.Lookup("BLOBGATE_TENANT")
		if shard == "" {
			shard = "default"
			if os.Getenv("BLOBGATE_TOKEN") == "" {
				shard = "001" // the old name of the setting (CINIM_STORAGE_TOKEN) served the shard 001 when none was named
			}
		}
		secrets[shard] = t
	}
	if len(secrets) == 0 {
		fatal("no tenant is served: set BLOBGATE_TENANTS or BLOBGATE_TOKEN")
	}
	for shard, sec := range secrets {
		if !auth.ValidTenant(shard) {
			fatal("a tenant is 1..64 of lowercase letters, digits, - and _: " + shard)
		}
		if len(sec) < 16 {
			fatal("the secret of tenant " + shard + " is shorter than 16 characters")
		}
	}
	return secrets
}

// migrateWait makes the tables; the database may come up after the module does (two minutes).
func migrateWait(ctx context.Context, c *rq.Client) {
	for tries := 0; ; tries++ {
		if err := db.Migrate(ctx, c); err == nil {
			break
		} else if tries >= 60 || ctx.Err() != nil {
			fatal("rqlite does not answer: " + err.Error())
		}
		time.Sleep(2 * time.Second)
	}
}

// listen makes the servers of the module (the main port, the shim, the S3 door and the metrics port when they are asked for, with TLS on each when a certificate is given), starts them, and
// returns them with the channel that their errors come on.
func listen(srv *api.Server, port int64) ([]*http.Server, chan error) {
	shimPort := envInt("BLOBGATE_SHIM_PORT", 18091)
	servers := []*http.Server{{Addr: fmt.Sprintf(":%d", port), Handler: srv.Handler(), ReadHeaderTimeout: 30 * time.Second}}
	if shimPort > 0 {
		// its own pool and socket timeouts (30 s), so that step code cannot take what the core's calls need
		servers = append(servers, &http.Server{Addr: fmt.Sprintf(":%d", shimPort), Handler: srv.ShimHandler(), ReadHeaderTimeout: 30 * time.Second, IdleTimeout: 30 * time.Second})
	}
	// the S3 door: off unless a port is given
	if p := envInt("BLOBGATE_S3_PORT", 0); p > 0 {
		servers = append(servers, &http.Server{Addr: fmt.Sprintf(":%d", p), Handler: srv.S3Handler(), ReadHeaderTimeout: 30 * time.Second, IdleTimeout: 120 * time.Second})
	}
	// the metrics on a port of their own, with no token, for a scraper inside the cluster (off by default; /metrics on the main port wants the admin token)
	if mp := envInt("BLOBGATE_METRICS_PORT", 0); mp > 0 {
		mux := http.NewServeMux()
		mux.Handle("/metrics", metrics.Handler())
		servers = append(servers, &http.Server{Addr: fmt.Sprintf(":%d", mp), Handler: mux, ReadHeaderTimeout: 10 * time.Second})
	}
	// TLS on every port when a certificate is given (TLS 1.2 or later; the certificate is read again when its files change)
	tlsOn := false
	if cf, kf := envfile.Lookup("BLOBGATE_TLS_CERT_FILE"), envfile.Lookup("BLOBGATE_TLS_KEY_FILE"); cf != "" || kf != "" {
		if cf == "" || kf == "" {
			fatal("BLOBGATE_TLS_CERT_FILE and BLOBGATE_TLS_KEY_FILE are set together")
		}
		cfg, err := tlsutil.Config(cf, kf)
		if err != nil {
			fatal(err.Error())
		}
		for _, s := range servers {
			s.TLSConfig = cfg
		}
		tlsOn = true
	}
	errc := make(chan error, len(servers))
	for _, s := range servers {
		go func(s *http.Server) {
			if tlsOn {
				errc <- s.ListenAndServeTLS("", "")
				return
			}
			errc <- s.ListenAndServe()
		}(s)
	}
	return servers, errc
}

// restoreIfEmpty waits for rqlite (two minutes), and when it has no table fills it from the newest backup. No backup is no reason to stop: the module starts empty.
func restoreIfEmpty(ctx context.Context, url string, log *slog.Logger) {
	cfg, err := backupConfigWait(ctx, url, log.Warn)
	if err != nil {
		fatal("BLOBGATE_RESTORE_ON_EMPTY is set and the backups are not: " + err.Error())
	}
	var empty bool
	for tries := 0; ; tries++ {
		if empty, err = backup.IsEmpty(ctx, url); err == nil {
			break
		}
		if tries >= 60 || ctx.Err() != nil {
			fatal("rqlite does not answer: " + err.Error())
		}
		time.Sleep(2 * time.Second)
	}
	if !empty {
		return
	}
	m, err := backup.RestoreWith(ctx, cfg, backup.Options{Fallback: envfile.Lookup("BLOBGATE_RESTORE_FALLBACK") == "1"})
	switch {
	case err == nil:
		log.Info("the database was empty and was restored", "backup", m.ID, "created", m.Created, "bytes", m.RawSize)
	case strings.Contains(err.Error(), "no backup was found"):
		log.Info("the database is empty and there is no backup: starting empty")
	default:
		// a backup that cannot be read is not a reason to start on an empty database and make new tables over what the backup would have restored
		fatal("the database is empty and the restore failed: " + err.Error())
	}
}

// backupLoop takes a backup every `every`; one replica at a time (the lease "backup").
func backupLoop(ctx context.Context, w *maint.Worker, url string, every time.Duration, log *slog.Logger) {
	cfg, err := backupConfigWait(ctx, url, log.Warn)
	if err != nil {
		log.Error("BLOBGATE_BACKUP_SECONDS is set and the backups are not", "error", err.Error())
		return
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			w.Release(context.Background(), "backup")
			return
		case <-t.C:
		}
		if ok, err := w.LeaseFor(ctx, "backup", every+time.Minute); err != nil || !ok {
			continue
		}
		m, err := backup.Backup(ctx, cfg)
		if err != nil {
			log.Error("backup failed", "error", err.Error())
			continue
		}
		metrics.BackupWritten(time.Now())
		log.Info("backup written", "id", m.ID, "bytes", m.RawSize, "blocks", len(m.Blocks))
	}
}
