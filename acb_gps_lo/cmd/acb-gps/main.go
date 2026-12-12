package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jacordobah/geolocaACB/ACB_GPS_Lo/internal/config"
	"github.com/jacordobah/geolocaACB/ACB_GPS_Lo/internal/control"
	"github.com/jacordobah/geolocaACB/ACB_GPS_Lo/internal/httpapi"
	"github.com/jacordobah/geolocaACB/ACB_GPS_Lo/internal/operationshttp"
	"github.com/jacordobah/geolocaACB/ACB_GPS_Lo/internal/outbox"
	"github.com/jacordobah/geolocaACB/ACB_GPS_Lo/internal/pathshttp"
	"github.com/jacordobah/geolocaACB/ACB_GPS_Lo/internal/policies"
	"github.com/jacordobah/geolocaACB/ACB_GPS_Lo/internal/redisstore"
	"github.com/jacordobah/geolocaACB/ACB_GPS_Lo/internal/server"
	"github.com/jacordobah/geolocaACB/ACB_GPS_Lo/internal/tracking"
	"github.com/redis/go-redis/v9"
)

type redisHealth struct {
	client    *redis.Client
	sentinels []*redis.SentinelClient
	master    string
}

func (r redisHealth) Ping(ctx context.Context) error {
	if err := r.client.Ping(ctx).Err(); err != nil {
		return err
	}
	if len(r.sentinels) == 0 {
		return nil
	}
	var lastErr error
	for _, sentinel := range r.sentinels {
		if err := sentinel.CkQuorum(ctx, r.master).Err(); err == nil {
			return nil
		} else {
			lastErr = err
		}
	}
	return fmt.Errorf("Redis Sentinel quorum unavailable: %w", lastErr)
}

type redisLog struct{ logger *slog.Logger }

func (r redisLog) Printf(ctx context.Context, format string, args ...interface{}) {
	r.logger.WarnContext(ctx, "redis client", "message", fmt.Sprintf(format, args...))
}

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(logger, os.Args[1:]); err != nil {
		logger.Error("application stopped", "error", err)
		os.Exit(1)
	}
}

func run(logger *slog.Logger, args []string) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	if len(args) == 1 && args[0] == "healthcheck" {
		return checkLocalReadiness(cfg.HTTPPort, cfg.RedisPingTimeout)
	}
	if len(args) != 0 {
		return fmt.Errorf("unknown command")
	}
	var catalog *policies.Catalog
	if cfg.PoliciesFile != "" {
		catalog, err = policies.LoadFile(cfg.PoliciesFile)
		if err != nil {
			return fmt.Errorf("load tracking policies: %w", err)
		}
	}

	redis.SetLogger(redisLog{logger})
	redisOptions := &redis.Options{
		Addr: cfg.RedisAddr, DialTimeout: cfg.RedisDialTimeout,
		ReadTimeout: cfg.RedisPingTimeout, WriteTimeout: cfg.RedisPingTimeout,
	}
	var tlsConfig *tls.Config
	if caFile := os.Getenv("GPS_REDIS_TLS_CA_FILE"); caFile != "" {
		roots := x509.NewCertPool()
		pem, err := os.ReadFile(caFile)
		if err != nil {
			return fmt.Errorf("read Redis TLS CA: %w", err)
		}
		if !roots.AppendCertsFromPEM(pem) {
			return fmt.Errorf("Redis TLS CA contains no certificates")
		}
		tlsConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	}
	var client, replica *redis.Client
	var sentinelClients []*redis.SentinelClient
	if len(cfg.RedisSentinelAddrs) != 0 {
		if tlsConfig == nil {
			return fmt.Errorf("GPS_REDIS_TLS_CA_FILE is required when Sentinel is enabled")
		}
		failoverOptions := &redis.FailoverOptions{
			MasterName: cfg.RedisMasterName, SentinelAddrs: cfg.RedisSentinelAddrs,
			DialTimeout: cfg.RedisDialTimeout, ReadTimeout: cfg.RedisPingTimeout,
			WriteTimeout: cfg.RedisPingTimeout, TLSConfig: tlsConfig,
		}
		client = redis.NewFailoverClient(failoverOptions)
		replicaOptions := *failoverOptions
		replicaOptions.ReplicaOnly = true
		replica = redis.NewFailoverClient(&replicaOptions)
		for _, addr := range cfg.RedisSentinelAddrs {
			sentinelClients = append(sentinelClients, redis.NewSentinelClient(&redis.Options{
				Addr: addr, DialTimeout: cfg.RedisDialTimeout, ReadTimeout: cfg.RedisPingTimeout,
				WriteTimeout: cfg.RedisPingTimeout, TLSConfig: tlsConfig,
			}))
		}
	} else {
		if tlsConfig != nil {
			host, _, err := net.SplitHostPort(cfg.RedisAddr)
			if err != nil {
				return err
			}
			tlsConfig.ServerName = host
			redisOptions.TLSConfig = tlsConfig
		}
		client = redis.NewClient(redisOptions)
	}
	defer client.Close()
	if replica != nil {
		defer replica.Close()
	}
	for _, sentinel := range sentinelClients {
		defer sentinel.Close()
	}
	store, err := redisstore.NewWithReadReplica(client, replica, cfg.GPSRetention, cfg.GPSSafetyMargin)
	if err != nil {
		return err
	}
	if catalog != nil {
		startupCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		err = store.RegisterPolicyDefinitions(startupCtx, catalog.References())
		cancel()
		if err != nil {
			return fmt.Errorf("register tracking policy definitions: %w", err)
		}
		logger.Info("tracking policy catalog validated", "definitions", len(catalog.References()))
	}
	tracker, err := tracking.NewService(store, cfg.GPSMaxObservationAge, cfg.GPSFutureSkew, nil, nil)
	if err != nil {
		return err
	}
	observations, err := httpapi.NewObservations(tracker, cfg.GPSMaxObservationBytes, cfg.GPSRequestTimeout)
	if err != nil {
		return err
	}
	var controlHandler, readsHandler http.Handler
	if cfg.ControlAPIEnabled || cfg.ReadAPIEnabled {
		verifier, err := control.NewGatewayVerifier(cfg.GatewayInternalToken, cfg.ControlAPIEnabled, cfg.ReadAPIEnabled)
		if err != nil {
			return fmt.Errorf("Gateway credential verifier: %w", err)
		}
		if cfg.ControlAPIEnabled {
			if catalog == nil {
				return fmt.Errorf("control API requires a validated tracking policy catalog")
			}
			reader, err := pathshttp.New(cfg.GatewayBaseURL, cfg.GatewayRoutesPath, cfg.GatewayRoutesToken, cfg.PathsHTTPTimeout, cfg.PathsMaxResponseBytes)
			if err != nil {
				return fmt.Errorf("geographic Gateway client: %w", err)
			}
			service, err := control.New(tracker, reader, catalog, store, cfg.ControlCredentialKey, cfg.ControlIssuanceWindow, nil)
			if err != nil {
				return fmt.Errorf("control service: %w", err)
			}
			controlHandler, err = httpapi.NewControl(service, verifier, cfg.ControlRequestTimeout)
			if err != nil {
				return fmt.Errorf("control handler: %w", err)
			}
			if cfg.ReadAPIEnabled {
				readsHandler, err = httpapi.NewReads(service, verifier, cfg.ReadRequestTimeout, cfg.ReadPageLimit, cfg.ReadMaxResponseBytes)
				if err != nil {
					return fmt.Errorf("read handler: %w", err)
				}
			}
		} else if cfg.ReadAPIEnabled {
			// Read-only composition still requires a controller with persisted scope checks.
			return fmt.Errorf("read API requires control API in this composition")
		}
	}
	listener, err := net.Listen("tcp", fmt.Sprintf(":%d", cfg.HTTPPort))
	if err != nil {
		return fmt.Errorf("listen HTTP: %w", err)
	}
	defer listener.Close()
	if certFile, keyFile := os.Getenv("GPS_TLS_CERT_FILE"), os.Getenv("GPS_TLS_KEY_FILE"); certFile != "" || keyFile != "" {
		if certFile == "" || keyFile == "" {
			return fmt.Errorf("GPS TLS certificate and key must both be set")
		}
		certificate, err := tls.LoadX509KeyPair(certFile, keyFile)
		if err != nil {
			return fmt.Errorf("load GPS TLS identity: %w", err)
		}
		listener = tls.NewListener(listener, &tls.Config{Certificates: []tls.Certificate{certificate}, MinVersion: tls.VersionTLS12})
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	workersCtx, stopWorkers := context.WithCancel(ctx)
	defer stopWorkers()
	recoveryDone := outbox.StartRecovery(workersCtx, store, logger, cfg.RecoveryPoll)
	var deliveryDone <-chan struct{}
	if cfg.OperationsEnabled {
		operationsClient, err := operationshttp.New(cfg.GatewayBaseURL, cfg.GatewayEventsPath, cfg.OperationsToken, cfg.OperationsHTTPTimeout, cfg.OperationsMaxResponse)
		if err != nil {
			return err
		}
		dispatcher, err := outbox.New(store, operationsClient, outbox.Config{Workers: cfg.OutboxWorkers, Poll: cfg.OutboxPoll, Lease: cfg.OutboxLease, RetryMin: cfg.OutboxRetryMin, RetryMax: cfg.OutboxRetryMax, MaxPerHour: cfg.OutboxMaxPerHour, DeliveredRetention: cfg.OutboxDeliveredRetention}, logger)
		if err != nil {
			return err
		}
		deliveryDone = dispatcher.Start(workersCtx)
		logger.Info("Operations event delivery enabled", "workers", cfg.OutboxWorkers)
	} else {
		logger.Info("Operations event delivery disabled; events remain in Redis")
	}
	logger.Info("HTTP server started", "port", cfg.HTTPPort)
	err = server.Serve(ctx, listener, server.HandlerWithReads(redisHealth{client: client, sentinels: sentinelClients, master: cfg.RedisMasterName}, cfg.RedisPingTimeout, logger, observations, controlHandler, readsHandler), cfg.ShutdownTimeout)
	stopWorkers()
	deadline := time.NewTimer(cfg.ShutdownTimeout)
	defer deadline.Stop()
	for _, done := range []<-chan struct{}{recoveryDone, deliveryDone} {
		if done == nil {
			continue
		}
		select {
		case <-done:
		case <-deadline.C:
			logger.Warn("worker shutdown deadline exceeded; claims remain recoverable")
			return err
		}
	}
	if err == nil {
		logger.Info("HTTP server stopped")
	}
	return err
}

func checkLocalReadiness(port int, timeout time.Duration) error {
	client := &http.Client{Timeout: timeout + time.Second}
	scheme, host := "http", "127.0.0.1"
	if os.Getenv("GPS_TLS_CERT_FILE") != "" {
		scheme, host = "https", "localhost"
		roots := x509.NewCertPool()
		pem, err := os.ReadFile(os.Getenv("SSL_CERT_FILE"))
		if err != nil {
			return fmt.Errorf("read GPS TLS CA: %w", err)
		}
		if !roots.AppendCertsFromPEM(pem) {
			return fmt.Errorf("GPS TLS CA contains no certificates")
		}
		client.Transport = &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}, DialContext: (&net.Dialer{Timeout: timeout}).DialContext}
	}
	response, err := client.Get(fmt.Sprintf("%s://%s:%d/health/ready", scheme, host, port))
	if err != nil {
		return fmt.Errorf("local readiness request: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("local readiness returned HTTP %d", response.StatusCode)
	}
	return nil
}
