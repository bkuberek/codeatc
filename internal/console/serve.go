package console

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"runtime/debug"
	"sync"
	"time"

	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/version"
)

const (
	// startupAttempts and startupBackoff are the short bounded retry of the first connection to the database: a
	// console that starts together with its database host waits a few seconds for it, and one whose database is
	// really away exits, so that its supervisor shows the failure.
	startupAttempts = 5
	startupBackoff  = time.Second
	// shutdownGrace is how long the requests in flight get to finish after the console is asked to stop.
	shutdownGrace = 10 * time.Second
	// retentionRetry is when a failed retention run is tried again, instead of waiting for the next night.
	retentionRetry = time.Hour
)

// Serve runs the console process: it opens the store, applies the migrations, listens on cfg.Listen, serves until
// ctx ends and then shuts down gracefully. An error that starting again cannot cure wraps ErrConfig; the other
// fatal errors are an unreachable database, a schema newer than this binary and a port that is taken.
func Serve(ctx context.Context, cfg Config, opts ...Option) error {
	o := newOptions(opts)
	st, err := openStore(ctx, cfg, o)
	if err != nil {
		return err
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		switch {
		case errors.Is(err, store.ErrSchemaTooNew):
			return fmt.Errorf("the database schema is newer than this binary: run a newer atc-tower: %w", err)
		case errors.Is(err, store.ErrChecksumMismatch):
			return fmt.Errorf("an applied migration differs from the one in this binary: %w", err)
		}
		return fmt.Errorf("apply the migrations: %w", err)
	}
	if version, err := st.SchemaVersion(ctx); err == nil {
		o.logger.Info("the database is ready", "backend", st.Backend(), "schema_version", version)
	}
	if history, err := st.UsageSlotMigration(ctx); err != nil {
		return err
	} else if history != nil {
		o.logger.Info("UTC usage slots retain original-zone legacy days", "legacy_days", history.LegacyDays, "original_zone", history.TimeZone, "cutover_at", history.CutoverAt)
	}
	if err := settleSettings(ctx, cfg, st, o); err != nil {
		return err
	}
	c, err := New(cfg, st, opts...)
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", cfg.Listen, err)
	}
	if o.boundListener != nil {
		o.boundListener(ln.Addr().String())
	}
	for _, warning := range cfg.Warnings {
		o.logger.Warn(warning)
	}
	base := cfg.BaseURL
	if base == "" {
		base = "from each request's Host (" + EnvBaseURL + " is unset)"
	}
	o.logger.Info("atc-tower started", "version", version.Version, "listen", ln.Addr().String(), "base_url", base,
		"mode", cfg.Mode, "access", cfg.Access)
	return c.Run(ctx, ln)
}

// openStore connects to the database, retrying a few times while it is unreachable. A connection string the
// driver cannot read is a configuration error, and a refusal the database gives (a wrong password) is final: only
// the errors of a database that is away or starting up are retried.
func openStore(ctx context.Context, cfg Config, o options) (*store.Store, error) {
	delay := o.startupBackoff
	var last error
	for attempt := 1; attempt <= o.startupAttempts; attempt++ {
		st, err := store.Open(ctx, cfg.DatabaseURL)
		if err == nil {
			return st, nil
		}
		if errors.Is(err, store.ErrDatabaseInUse) {
			return nil, err // another console holds the SQLite file: waiting does not cure it
		}
		if errors.Is(err, store.ErrBadConnString) {
			return nil, fmt.Errorf("%w: %s is neither a Postgres URL nor sqlite:///absolute/path", ErrConfig, EnvDatabaseURL)
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		last = err
		if !store.IsUnavailable(err) || attempt == o.startupAttempts {
			break
		}
		o.logger.Warn("the database is not reachable: trying again", "attempt", attempt, "of", o.startupAttempts, "wait", delay.String())
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(delay):
		}
		delay *= 2
	}
	return nil, fmt.Errorf("the database is not reachable: %w", last)
}

// Run serves on the listener and runs the background jobs until ctx ends, then shuts down: the streams end, the
// requests in flight get shutdownGrace to finish, and the jobs stop. It returns nil after a requested stop.
func (c *Console) Run(ctx context.Context, ln net.Listener) error {
	srv := &http.Server{
		Handler:           c.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second,
		IdleTimeout:       120 * time.Second,
		ErrorLog:          slog.NewLogLogger(c.log.Handler(), slog.LevelWarn),
	}
	jobsCtx, stopJobs := context.WithCancel(context.Background())
	var jobs sync.WaitGroup
	c.startJobs(jobsCtx, &jobs)
	defer func() {
		stopJobs()
		jobs.Wait()
	}()

	served := make(chan error, 1)
	go func() { served <- srv.Serve(ln) }()
	select {
	case err := <-served:
		c.Close()
		c.background.Wait()
		return fmt.Errorf("serve: %w", err)
	case <-ctx.Done():
	}

	c.log.Info("atc-tower is shutting down")
	c.Close()
	shutdown, cancel := context.WithTimeout(context.Background(), shutdownGrace)
	defer cancel()
	if err := srv.Shutdown(shutdown); err != nil {
		c.log.Warn("requests were still running at shutdown: closing them", "error", err)
		_ = srv.Close()
	}
	servedErr := <-served
	c.background.Wait()
	if servedErr != nil && !errors.Is(servedErr, http.ErrServerClosed) {
		return fmt.Errorf("serve: %w", servedErr)
	}
	return nil
}

// startJobs starts the expiry sweep and the nightly retention.
func (c *Console) startJobs(ctx context.Context, wg *sync.WaitGroup) {
	wg.Add(2)
	go func() {
		defer wg.Done()
		c.every(ctx, "expiry sweep", c.opts.sweepEvery, c.Sweep)
	}()
	go func() {
		defer wg.Done()
		c.retention(ctx)
	}()
}

// every runs a job now and then on an interval until ctx ends. It logs when the job starts failing and when it
// recovers, not on every failure, so a database that is away does not fill the log.
func (c *Console) every(ctx context.Context, name string, interval time.Duration, job func(context.Context) error) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	failing := false
	for {
		err := c.guard(ctx, job)
		switch {
		case err != nil && !failing:
			c.log.Error("job failed", "job", name, "error", err)
			failing = true
		case err == nil && failing:
			c.log.Info("job recovered", "job", name)
			failing = false
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// guard runs a job and turns its panic into an error, so a bug in a job does not take the console down.
func (c *Console) guard(ctx context.Context, job func(context.Context) error) error {
	return Guard(ctx, job)
}

// PanicError is the error Guard returns for a job that panicked. Stack is the goroutine's stack at the panic.
type PanicError struct {
	Value any
	Stack []byte
}

func (e *PanicError) Error() string { return fmt.Sprintf("panic: %v", e.Value) }

// Guard runs a job and turns its panic into a *PanicError, so a bug in a job does not take the console down. The
// modules use it for the stages of their own loops.
func Guard(ctx context.Context, job func(context.Context) error) (err error) {
	defer func() {
		if v := recover(); v != nil {
			err = &PanicError{Value: v, Stack: debug.Stack()}
		}
	}()
	return job(ctx)
}

// retention runs the retention job every night at 03:30 in the console's time zone (data-model.md, "Retention").
// It takes the zone from the settings each time it schedules a run, and a change of the zone wakes it, so the next
// run moves at once. A run that fails is tried again after retentionRetry, until one succeeds; only then does it
// wait for the next 03:30.
func (c *Console) retention(ctx context.Context) {
	retry := false
	for {
		if !retry && !c.waitForRetentionRun(ctx) {
			return
		}
		report, err := c.RunRetention(ctx)
		if err != nil {
			c.log.Error("retention failed: trying again later", "error", err, "wait", retentionRetry.String())
			select {
			case <-ctx.Done():
				return
			case <-c.opts.after(retentionRetry):
			}
			retry = true
			continue
		}
		retry = false
		c.log.Info("retention ran", "approvals_expired", report.ApprovalsExpired, "daily_rollup_rows", report.DailyRollupRows, "deleted", report.Deleted)
	}
}

// waitForRetentionRun waits until the next 03:30 in the console's zone, and reports false when ctx ends first. A
// change of the zone while it waits moves the run.
func (c *Console) waitForRetentionRun(ctx context.Context) bool {
	for {
		s, err := c.st.GetSettings(ctx)
		if err != nil {
			c.log.Error("retention is not scheduled: trying again later", "error", err, "wait", retentionRetry.String())
			select {
			case <-ctx.Done():
				return false
			case <-c.opts.after(retentionRetry):
			}
			continue
		}
		next, err := store.NextRetentionRun(c.now(), s.TimeZone)
		if err != nil {
			// No zone is settled, which only a console built without Serve can be in: wait for one.
			select {
			case <-ctx.Done():
				return false
			case <-c.zoneChanged:
			}
			continue
		}
		select {
		case <-ctx.Done():
			return false
		case <-c.zoneChanged:
			continue
		case <-c.opts.after(next.Sub(c.now())):
			return true
		}
	}
}
