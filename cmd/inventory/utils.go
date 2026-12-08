// SPDX-FileCopyrightText: Contributors to the Gardener project
//
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/url"
	"os"

	"github.com/hibiken/asynq"
	"github.com/olekukonko/tablewriter"
	"github.com/olekukonko/tablewriter/tw"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/extra/bundebug"
	"github.com/uptrace/bun/migrate"
	"github.com/urfave/cli/v2"

	"github.com/gardener/inventory/internal/pkg/migrations"
	"github.com/gardener/inventory/pkg/core/config"
	asynqutils "github.com/gardener/inventory/pkg/utils/asynq"
	workerutils "github.com/gardener/inventory/pkg/utils/asynq/worker"
	dbutils "github.com/gardener/inventory/pkg/utils/db"
	slogutils "github.com/gardener/inventory/pkg/utils/slog"
)

// na is the const used to represent N/A values
const na = "N/A"

// configKey is the key used to store the parsed configuration in the context
type configKey struct{}

// errNoDashboardAddress is an error, which is returned when the Dashboard
// service was not configured with a bind address.
var errNoDashboardAddress = errors.New("no bind address specified")

// errNoServiceCredentials is an error, which is returned when a cloud provider
// API service (e.g. AWS, GCP, etc.)  does not have any named credentials
// configured.
var errNoServiceCredentials = errors.New("no credentials specified for service")

// errUnknownNamedCredentials is an error which is returned when a service is
// using an unknown named credentials.
var errUnknownNamedCredentials = errors.New("unknown named credentials")

// errNoAuthenticationMethod is an error, which is returned when no
// authentication method was specified in named credentials.
var errNoAuthenticationMethod = errors.New("no authentication method specified")

// errUnknownAuthenticationMethod is an error, which is returned when using an
// unknown/unsupported authentication method in named credentials.
var errUnknownAuthenticationMethod = errors.New("unknown authentication method specified")

// getConfig extracts and returns the [config.Config] from app's context.
func getConfig(ctx *cli.Context) *config.Config {
	conf, ok := ctx.Context.Value(configKey{}).(*config.Config)
	if !ok {
		return &config.Config{}
	}

	return conf
}

// validateDashboardConfig validates the Dashboard service configuration.
func validateDashboardConfig(conf *config.Config) error {
	if conf.Dashboard.Address == "" {
		return errNoDashboardAddress
	}

	_, err := url.Parse(conf.Dashboard.PrometheusEndpoint)

	return err
}

// newLogger creates a new [slog.Logger] based on the provided [config.Config]
// spec, which outputs to the given [io.Writer].
func newLogger(w io.Writer, conf *config.Config) (*slog.Logger, error) {
	return slogutils.NewFromConfig(w, conf.Logging)
}

// newRedisClientOpt returns a new [asynq.RedisClientOpt] from the given config.
func newRedisClientOpt(conf *config.Config) (asynq.RedisClientOpt, error) {
	return asynqutils.NewRedisClientOptFromConfig(conf.Redis)
}

// newAsynqClient creates a new [asynq.Client] from the given config
func newAsynqClient(conf *config.Config) (*asynq.Client, error) {
	redisClientOpt, err := newRedisClientOpt(conf)
	if err != nil {
		return nil, err
	}

	return asynq.NewClient(redisClientOpt), nil
}

// newInspector returns a new [asynq.Inspector] from the given config.
func newInspector(conf *config.Config) (*asynq.Inspector, error) {
	redisClientOpt, err := newRedisClientOpt(conf)
	if err != nil {
		return nil, err
	}

	return asynq.NewInspector(redisClientOpt), nil
}

// newWorker creates a new [workerutils.Worker] from the given config.
func newWorker(ctx context.Context, conf *config.Config) (*workerutils.Worker, error) {
	redisClientOpt, err := newRedisClientOpt(conf)
	if err != nil {
		return nil, err
	}

	opts := make([]workerutils.Option, 0) //nolint:prealloc
	logLevel := asynq.InfoLevel
	if conf.Debug {
		logLevel = asynq.DebugLevel
	}

	opts = append(opts, workerutils.WithLogLevel(logLevel))
	opts = append(opts, workerutils.WithErrorHandler(asynqutils.NewDefaultErrorHandler()))
	worker := workerutils.NewFromConfig(ctx, redisClientOpt, conf.Worker, opts...)

	// Configure middlewares
	disabledTasks := make([]string, 0)
	for _, item := range conf.Worker.DisabledTasks {
		disabledTasks = append(disabledTasks, item.Name)
	}

	middlewares := []asynq.MiddlewareFunc{
		asynqutils.NewDisabledTasksMiddleware(disabledTasks),
		asynqutils.NewLoggerMiddleware(slog.Default()),
		asynqutils.NewConfigMiddleware(conf),
		asynqutils.NewMeasuringMiddleware(),
		asynqutils.NewMetricsMiddleware(),
	}
	worker.UseMiddlewares(middlewares...)

	return worker, nil
}

// newDB returns a new [bun.DB] database from the given config.
func newDB(conf *config.Config) (*bun.DB, error) {
	db, err := dbutils.NewFromConfig(conf.Database)
	if err != nil {
		return nil, err
	}
	db = db.WithQueryHook(bundebug.NewQueryHook(bundebug.WithVerbose(conf.Debug)))

	return db, nil
}

// newMigrator creates a new [github.com/uptrace/bun/migrate.Migrator] from the
// given config.
func newMigrator(conf *config.Config, db *bun.DB) (*migrate.Migrator, error) {
	// By default we will use the bundled migrations, unless we have an
	// explicitly specified alternate migrations directory.
	m := migrations.Migrations
	migrationDir := conf.Database.MigrationDirectory

	if migrationDir != "" {
		m = migrate.NewMigrations(migrate.WithMigrationsDirectory(migrationDir))
		err := m.Discover(os.DirFS(migrationDir))
		switch {
		case err == nil:
			break // nolint: revive
		case errors.Is(err, fs.ErrNotExist):
			slog.Warn(
				"falling back to bundled migrations",
				"reason", "migration path does not exist",
				"path", migrationDir,
			)
			m = migrations.Migrations
		default:
			// Any other error should bubble up to the caller
			return nil, fmt.Errorf("failed to discover migrations from %s: %w", migrationDir, err)
		}
	}

	migrator := migrate.NewMigrator(db, m, migrate.WithMarkAppliedOnSuccess(true))

	return migrator, nil
}

// newScheduler creates a new [asynq.Scheduler] from the given config.
func newScheduler(conf *config.Config) (*asynq.Scheduler, error) {
	redisClientOpt, err := newRedisClientOpt(conf)
	if err != nil {
		return nil, err
	}

	// TODO: Logger, etc.
	// TODO: PostEnqueue hook to emit metrics per tasks
	preEnqueueFunc := func(t *asynq.Task, _ []asynq.Option) {
		slog.Info("enqueueing task", "name", t.Type())
	}

	errEnqueueFunc := func(t *asynq.Task, _ []asynq.Option, err error) {
		slog.Error("failed to enqueue", "name", t.Type(), "error", err)
	}

	logLevel := asynq.InfoLevel
	if conf.Debug {
		logLevel = asynq.DebugLevel
	}

	opts := &asynq.SchedulerOpts{
		PreEnqueueFunc: preEnqueueFunc,
		// TODO: EnqueueErrorHandler is deprecated; migrate to PostEnqueueFunc.
		EnqueueErrorHandler: errEnqueueFunc, //nolint:staticcheck
		LogLevel:            logLevel,
	}

	if conf.Scheduler.DefaultQueue == "" {
		conf.Scheduler.DefaultQueue = config.DefaultQueueName
	}

	scheduler := asynq.NewScheduler(redisClientOpt, opts)

	return scheduler, nil
}

// newTableWriter creates a new [tablewriter.Table] with the given [io.Writer]
// and headers
func newTableWriter(w io.Writer, headers []string) *tablewriter.Table {
	opts := []tablewriter.Option{
		tablewriter.WithHeader(headers),
		tablewriter.WithRendition(
			tw.Rendition{
				Borders: tw.Border{
					Top:    tw.Off,
					Bottom: tw.Off,
					Left:   tw.Off,
					Right:  tw.Off,
				},
			},
		),
	}
	table := tablewriter.NewWriter(w).Options(opts...)

	table.Configure(func(cfg *tablewriter.Config) {
		cfg.Row.Alignment.Global = tw.AlignLeft
		cfg.Row.Formatting.AutoWrap = tw.WrapNone
		cfg.Header.Alignment.Global = tw.AlignLeft
	})

	return table
}
