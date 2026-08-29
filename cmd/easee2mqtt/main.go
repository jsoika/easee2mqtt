// Command easee2mqtt mirrors the state of an Easee wallbox onto MQTT and
// executes MQTT commands on it, reaching the charger through the Easee cloud
// API (SignalR stream plus REST).
//
// Configuration is environment only. Required:
//
//	MQTT_BROKER        broker URL, e.g. tcp://192.168.1.10:1883
//	EASEE_USERNAME     login of the Easee account
//	EASEE_PASSWORD     its password, or EASEE_PASSWORD_FILE pointing at a file
//	                   holding it; these are account wide credentials with access
//	                   to every charger on the account
//	EASEE_MAX_CURRENT  rated current of the installation in A (the fuse of the
//	                   supply line, not the maximum of the wallbox); no default
//
// Optional variables (defaults in brackets):
//
//	MQTT_USERNAME / MQTT_PASSWORD  broker credentials [empty, anonymous]
//	MQTT_CLIENT_ID_PREFIX          client id prefix, charger id is appended [easee2mqtt]
//	MQTT_TOPIC_PREFIX              root of the topic tree [easee2mqtt]
//	MQTT_REPUBLISH_INTERVAL        how often the known state is re-sent, 0 disables it [15s]
//	EASEE_CHARGERS                 chargers to serve, empty serves the whole account [all]
//	EASEE_MIN_CURRENT              lowest current a setpoint is clamped to [6]
//	EASEE_WRITE_INTERVAL           shortest gap between two current writes [5s]
//	EASEE_CURRENT_STEP             smallest change in A worth a write [0.5]
//	EASEE_STALE_AFTER              stream silence after which the state is outdated [20m]
//	EASEE_OFFLINE_DELAY            age of the charger's own pulse before it counts
//	                               as offline; it pulses slowly, hence the value [17m]
//	EASEE_CURRENT_TTL              expiry sent with every setpoint, so a dead bridge
//	                               cannot leave one stuck; 0 means no expiry [30m]
//	EASEE_START_CURRENT_WORKAROUND start a session at 7 A, working around a firmware
//	                               that delays a 6 A start by minutes [true]
//	HEALTH_LISTEN_ADDR             address of the /healthz endpoint [:8080]
//	LOG_LEVEL                      debug|info|warn|error [info]
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jsoika/easee2mqtt/src/backend"
	"github.com/jsoika/easee2mqtt/src/bridge"
	"github.com/jsoika/easee2mqtt/src/config"
	"github.com/jsoika/easee2mqtt/src/easee"
	"github.com/jsoika/easee2mqtt/src/mqtt"
	"github.com/jsoika/easee2mqtt/src/publisher"
)

// discoveryTimeout bounds the one network round trip the cloud backend makes
// before the bridge is wired up. Without it a hanging cloud would leave the
// process alive but silent, with no topics and no health endpoint.
const discoveryTimeout = 30 * time.Second

func main() {
	// The distroless runtime image has neither shell nor curl, so the binary
	// probes its own /healthz endpoint for the Docker HEALTHCHECK.
	healthcheck := flag.Bool("healthcheck", false, "probe the local /healthz endpoint and exit")
	flag.Parse()

	if *healthcheck {
		if err := probeHealth(os.Getenv("HEALTH_LISTEN_ADDR")); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}

	if err := run(); err != nil {
		slog.Error("fatal", "error", err)
		os.Exit(1)
	}
}

func probeHealth(addr string) error {
	if addr == "" {
		addr = ":8080"
	}
	if strings.HasPrefix(addr, ":") {
		addr = "127.0.0.1" + addr
	}

	client := &http.Client{Timeout: 3 * time.Second}
	response, err := client.Get("http://" + addr + "/healthz")
	if err != nil {
		return fmt.Errorf("healthcheck: %w", err)
	}
	defer response.Body.Close()

	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("healthcheck: status %d", response.StatusCode)
	}
	return nil
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("configuration: %w", err)
	}

	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: cfg.LogLevel}))
	slog.SetDefault(logger)
	logger.Info("starting easee2mqtt",
		"broker", cfg.MQTTBroker,
		"topic_prefix", cfg.MQTTTopicPrefix)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// The wiring is circular by nature — the broker delivers commands to the
	// backend, the backend reports state back to the broker. Both directions are
	// therefore declared here and filled in once their other half exists;
	// nothing can travel either way before Run and Connect at the end of this
	// function.
	var state *publisher.Publisher
	var router *backend.Router

	active, err := easee.New(cfg, logger, func(chargerID string, update bridge.State) {
		state.Update(chargerID, update)
	})
	if err != nil {
		return fmt.Errorf("backend: %w", err)
	}
	router = backend.NewRouter(active, logger)

	discoveryCtx, cancelDiscovery := context.WithTimeout(ctx, discoveryTimeout)
	chargerIDs, err := active.Chargers(discoveryCtx)
	cancelDiscovery()
	if err != nil {
		return fmt.Errorf("backend: discover chargers: %w", err)
	}
	if len(chargerIDs) == 0 {
		return fmt.Errorf("backend: no chargers to serve")
	}
	logger.Info("serving chargers", "chargers", chargerIDs)

	// Every charger gets its own broker connection and its own topic namespace,
	// see internal/mqtt for why the connections are not shared.
	clients := make(map[string]*mqtt.Client, len(chargerIDs))
	publisherClients := make(map[string]publisher.Client, len(chargerIDs))
	mqttCfg := mqtt.Config{
		Broker:         cfg.MQTTBroker,
		Username:       cfg.MQTTUsername,
		Password:       cfg.MQTTPassword,
		ClientIDPrefix: cfg.MQTTClientIDPrefix,
		TopicPrefix:    cfg.MQTTTopicPrefix,
	}
	for _, chargerID := range chargerIDs {
		client := mqtt.New(mqttCfg, chargerID, logger, func(command, payload string) {
			router.Command(chargerID, command, payload)
		})
		clients[chargerID] = client
		publisherClients[chargerID] = client
	}

	state = publisher.New(publisherClients, logger)

	backendDone := make(chan error, 1)
	go func() { backendDone <- active.Run(ctx) }()

	// Started after the backend exists, because a retained command may be
	// delivered the moment the subscription is established.
	for chargerID, client := range clients {
		client.SetOnConnect(func() { state.PublishAll(chargerID) })
		client.SetOnRestore(func(payload string) { router.Restore(chargerID, payload) })
		client.Connect()
	}

	var republish sync.WaitGroup
	if cfg.MQTTRepublishInterval > 0 {
		republish.Add(1)
		go func() {
			defer republish.Done()
			state.Republish(ctx, cfg.MQTTRepublishInterval)
		}()
		logger.Info("periodic state republish enabled", "interval", cfg.MQTTRepublishInterval.String())
	} else {
		logger.Warn("periodic state republish disabled, consumers need a very long or no timeout")
	}

	health := &http.Server{
		Addr:              cfg.HealthListenAddr,
		Handler:           healthHandler(chargerIDs, clients, active),
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		if err := health.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("health endpoint stopped", "error", err)
		}
	}()
	logger.Info("health endpoint listening", "addr", cfg.HealthListenAddr)

	// A backend that gives up on its own is as much a reason to shut down as a
	// signal is; otherwise the bridge would keep answering /healthz while
	// nothing behind it works any more.
	var backendErr error
	select {
	case <-ctx.Done():
	case backendErr = <-backendDone:
		stop()
	}
	logger.Info("shutting down")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := health.Shutdown(shutdownCtx); err != nil {
		logger.Warn("health endpoint shutdown", "error", err)
	}
	// The republish goroutine publishes; it has to be gone before the broker
	// connections are closed.
	republish.Wait()
	for _, client := range clients {
		client.Close()
	}
	return backendErr
}

// healthHandler answers the Docker healthcheck. Liveness is the broker
// connection plus the backend being able to work at all; a single charger that
// is unplugged or asleep is normal operation and only shows in its own line.
func healthHandler(chargerIDs []string, clients map[string]*mqtt.Client, active backend.Backend) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		backendErr := active.Healthy()
		healthy := backendErr == nil

		body := ""
		if backendErr != nil {
			body += fmt.Sprintf("backend: %v\n", backendErr)
		} else {
			body += "backend: ok\n"
		}
		for _, id := range chargerIDs {
			mqttConnected := clients[id].Connected()
			healthy = healthy && mqttConnected
			body += fmt.Sprintf("%s mqtt=%t\n", id, mqttConnected)
		}

		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		if !healthy {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
		fmt.Fprint(w, body)
	})
	return mux
}
