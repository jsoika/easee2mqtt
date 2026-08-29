// Package mqtt is the I/O layer towards the MQTT broker. It publishes the state
// of a charge point and delivers the incoming commands; what the payloads mean
// is decided in internal/bridge.
package mqtt

import (
	"fmt"
	"log/slog"
	"time"

	paho "github.com/eclipse/paho.mqtt.golang"

	"github.com/jsoika/easee2mqtt/src/bridge"
)

const (
	// State topics are retained so a restarting consumer (evcc) immediately
	// sees the last known values instead of waiting for the next update.
	retainState = true
	// QoS 1 (at least once): state updates are idempotent, but they must not be
	// lost when the broker connection flaps.
	qosAtLeastOnce = 1

	connectTimeout = 10 * time.Second
	publishTimeout = 5 * time.Second
)

// Config holds the broker connection parameters shared by all charge points.
type Config struct {
	Broker         string
	Username       string
	Password       string
	ClientIDPrefix string
	// TopicPrefix is the root of the topic tree, already validated by
	// internal/config.
	TopicPrefix string
}

// CommandHandler is called for every received command topic of the charge
// point, with the command suffix (bridge.TopicSetEnable or
// bridge.TopicSetMaxCurrent) and the raw payload.
type CommandHandler func(command string, payload string)

// Client is the broker connection of exactly one charge point.
//
// One connection per charge point is deliberate: MQTT allows a single last will
// per connection, and the topic schema requires the LWT on
// <prefix>/<cp_id>/available. A shared connection could only ever mark one
// charge point as unavailable when the bridge dies.
type Client struct {
	chargePointID string
	topicPrefix   string
	log           *slog.Logger
	paho          paho.Client
	onConnect     func()
	onRestore     func(payload string)
}

// New builds the client; the broker connection is opened by Connect.
func New(cfg Config, chargePointID string, logger *slog.Logger, onCommand CommandHandler) *Client {
	c := &Client{
		chargePointID: chargePointID,
		topicPrefix:   cfg.TopicPrefix,
		log:           logger.With("component", "mqtt", "charge_point", chargePointID),
	}

	opts := paho.NewClientOptions().
		AddBroker(cfg.Broker).
		SetClientID(fmt.Sprintf("%s-%s", cfg.ClientIDPrefix, chargePointID)).
		SetOrderMatters(false).
		SetCleanSession(true).
		SetConnectTimeout(connectTimeout).
		// Keep retrying instead of exiting: broker and bridge are usually
		// started together and the broker may simply be slower.
		SetConnectRetry(true).
		SetConnectRetryInterval(5*time.Second).
		SetAutoReconnect(true).
		SetMaxReconnectInterval(30*time.Second).
		SetWill(bridge.BuildTopic(cfg.TopicPrefix, chargePointID, bridge.TopicAvailable),
			bridge.FormatBool(false), qosAtLeastOnce, retainState)

	if cfg.Username != "" {
		opts.SetUsername(cfg.Username)
		opts.SetPassword(cfg.Password)
	}

	opts.SetConnectionLostHandler(func(_ paho.Client, err error) {
		c.log.Warn("mqtt connection lost, reconnecting", "error", err)
	})
	opts.SetOnConnectHandler(func(client paho.Client) {
		c.log.Info("mqtt connected", "broker", cfg.Broker)
		// Subscriptions do not survive a reconnect with a clean session, so
		// they are renewed on every connect.
		filter := bridge.BuildCommandFilter(cfg.TopicPrefix, chargePointID)
		token := client.Subscribe(filter, qosAtLeastOnce, func(_ paho.Client, msg paho.Message) {
			c.dispatch(msg, onCommand)
		})
		if token.Wait() && token.Error() != nil {
			c.log.Error("mqtt subscribe failed", "topic", filter, "error", token.Error())
			return
		}
		c.log.Info("mqtt subscribed", "topic", filter)

		// The retained current limit is the bridge reading back its own state
		// after a restart. The subscription stays open for simplicity; the echo
		// of our own publishes is ignored by the restore handler, which never
		// overwrites a limit that is already known.
		restoreTopic := bridge.BuildTopic(cfg.TopicPrefix, chargePointID, bridge.TopicMaxCurrent)
		restoreToken := client.Subscribe(restoreTopic, qosAtLeastOnce, func(_ paho.Client, msg paho.Message) {
			if c.onRestore != nil {
				c.onRestore(string(msg.Payload()))
			}
		})
		if restoreToken.Wait() && restoreToken.Error() != nil {
			c.log.Error("mqtt subscribe failed", "topic", restoreTopic, "error", restoreToken.Error())
		}

		if c.onConnect != nil {
			c.onConnect()
		}
	})

	c.paho = paho.NewClient(opts)
	return c
}

// SetOnConnect registers a callback that runs after every successful (re)connect,
// used to republish the retained state the broker may have missed.
func (c *Client) SetOnConnect(fn func()) {
	c.onConnect = fn
}

// SetOnRestore registers the callback for the retained current limit of this
// charge point. Both setters must be called before Connect.
func (c *Client) SetOnRestore(fn func(payload string)) {
	c.onRestore = fn
}

// Connect starts the broker connection and returns immediately.
//
// A broker that is not up yet must not stop the bridge from starting: charge
// points can already connect, and paho keeps retrying in the background. The
// outcome is therefore reported through the log, not through a return value.
func (c *Client) Connect() {
	token := c.paho.Connect()
	go func() {
		if token.Wait() && token.Error() != nil {
			c.log.Error("mqtt connect failed", "error", token.Error())
		}
	}()
}

// Publish writes a retained state update below the charge point namespace.
//
// Callers are backend state callbacks, so this must not stall while the broker
// is away: an unconnected client fails fast instead of running into the
// timeout. The state missed during an outage is replayed after the reconnect.
func (c *Client) Publish(topicSuffix, payload string) error {
	topic := bridge.BuildTopic(c.topicPrefix, c.chargePointID, topicSuffix)
	if !c.Connected() {
		return fmt.Errorf("publish %s: not connected to broker", topic)
	}
	token := c.paho.Publish(topic, qosAtLeastOnce, retainState, payload)
	if !token.WaitTimeout(publishTimeout) {
		return fmt.Errorf("publish %s: timeout after %s", topic, publishTimeout)
	}
	if err := token.Error(); err != nil {
		return fmt.Errorf("publish %s: %w", topic, err)
	}
	c.log.Debug("published", "topic", topic, "payload", payload)
	return nil
}

// Connected reports whether the broker connection is actually open.
// paho's IsConnected already returns true while a retry is still in progress,
// which would make both the health endpoint and Publish too optimistic.
func (c *Client) Connected() bool {
	return c.paho.IsConnectionOpen()
}

// Close publishes the offline marker and disconnects gracefully. The last will
// only covers the unclean case, so a planned shutdown has to say so itself.
func (c *Client) Close() {
	if err := c.Publish(bridge.TopicAvailable, bridge.FormatBool(false)); err != nil {
		c.log.Warn("could not publish offline state", "error", err)
	}
	c.paho.Disconnect(250)
}

func (c *Client) dispatch(msg paho.Message, onCommand CommandHandler) {
	chargePointID, command, err := bridge.ParseCommandTopic(c.topicPrefix, msg.Topic())
	if err != nil {
		c.log.Warn("ignoring message on unexpected topic", "topic", msg.Topic(), "error", err)
		return
	}
	if chargePointID != c.chargePointID {
		c.log.Warn("ignoring command for foreign charge point", "topic", msg.Topic())
		return
	}
	c.log.Info("command received", "command", command, "payload", string(msg.Payload()))
	onCommand(command, string(msg.Payload()))
}
