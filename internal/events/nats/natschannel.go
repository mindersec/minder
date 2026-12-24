// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

// Package nats provides a nats+cloudevents implementation of the eventer interface
package nats

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/ThreeDotsLabs/watermill/message"
	ce_observability "github.com/cloudevents/sdk-go/observability/opentelemetry/v2/client"
	cejsm "github.com/cloudevents/sdk-go/protocol/nats_jetstream/v2"
	cloudevents "github.com/cloudevents/sdk-go/v2"
	"github.com/cloudevents/sdk-go/v2/client"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/rs/zerolog"

	"github.com/mindersec/minder/internal/engine/entities"
	"github.com/mindersec/minder/internal/events/common"
	serverconfig "github.com/mindersec/minder/pkg/config/server"
)

// BuildNatsChannelDriver creates a new event driver using
// CloudEvents with the NATS-JetStream transport
func BuildNatsChannelDriver(cfg *serverconfig.EventConfig) (message.Publisher, message.Subscriber, common.DriverCloser, error) {
	adapter := &cloudEventsNatsAdapter{cfg: &cfg.Nats}
	return adapter, adapter, func() {}, nil
}

// CloudEventsNatsPublisher actually consumes a _set_ of NATS topics,
// because CloudEvents-Jetstream has a separate Consumer for each topic
type cloudEventsNatsAdapter struct {
	cfg  *serverconfig.NatsConfig
	lock sync.Mutex
	// Keep a cache of the topics we subscribe/publish to. Publishing and
	// subscribing use separate protocols, because only the subscribe side
	// binds to the explicitly created consumer.
	topics map[topicKey]topicState
}

type topicKey struct {
	subject   string
	subscribe bool
}

type topicState struct {
	ceProtocol cejsm.Protocol
	ceClient   cloudevents.Client
}

var _ message.Subscriber = (*cloudEventsNatsAdapter)(nil)

var _ message.Publisher = (*cloudEventsNatsAdapter)(nil)

// Close implements message.Subscriber and message.Publisher.
func (c *cloudEventsNatsAdapter) Close() error {
	zerolog.Ctx(context.Background()).Info().Msg("Closing NATS event driver")
	c.lock.Lock()
	defer c.lock.Unlock()
	// We want to try to close all the consumers, but some may fail
	var gotErr error
	for key, state := range c.topics {
		err := state.ceProtocol.Close(context.Background())
		if err != nil {
			gotErr = err
		} else {
			delete(c.topics, key)
		}
	}
	return gotErr
}

// Ensure that we have a consumer for this topic. When subscribe is true, the
// JetStream consumer is created up front and the subscription binds to it.
func (c *cloudEventsNatsAdapter) ensureTopic(
	ctx context.Context, topic string, queue string, subscribe bool,
) (*topicState, error) {
	c.lock.Lock()
	defer c.lock.Unlock()

	if c.topics == nil {
		c.topics = make(map[topicKey]topicState)
	}

	key := topicKey{subject: topic, subscribe: subscribe}
	state, ok := c.topics[key]
	if ok {
		return &state, nil
	}
	opts := []nats.Option{
		nats.Name("minder"),
		// TODO: set TLS config
		// TODO: set UserJWT
	}
	jetstreamOpts := []nats.JSOpt{}
	subOpts := []nats.SubOpt{}
	// Pre-create the Stream to work around the SDK creating it as "stream.*" rather then "stream.>"
	// We can remove this after https://github.com/cloudevents/sdk-go/pull/1084 is merged and released
	if err := c.ensureStream(ctx); err != nil {
		return nil, err
	}
	if subscribe {
		if err := c.ensureConsumer(ctx, topic, queue); err != nil {
			return nil, fmt.Errorf("error creating consumer %q: %w", queue, err)
		}
		subOpts = append(subOpts, nats.Bind(c.cfg.Prefix, queue))
	}

	consumer, err := cejsm.NewProtocol(
		c.cfg.URL, c.cfg.Prefix, topic, topic,
		opts, jetstreamOpts, subOpts,
		cejsm.WithConsumerOptions(cejsm.WithQueueSubscriber(queue)))
	if err != nil {
		return nil, err
	}

	ceSub, err := cloudevents.NewClient(consumer,
		client.WithObservabilityService(ce_observability.NewOTelObservabilityService()))
	if err != nil {
		_ = consumer.Close(ctx)
		return nil, err
	}
	state = topicState{
		ceProtocol: *consumer,
		ceClient:   ceSub,
	}
	c.topics[key] = state
	return &state, nil
}

func (c *cloudEventsNatsAdapter) ensureStream(ctx context.Context) error {
	conn, err := nats.Connect(c.cfg.URL)
	if err != nil {
		return err
	}
	defer conn.Close()
	js, err := jetstream.New(conn)
	if err != nil {
		return err
	}
	_, err = js.CreateOrUpdateStream(ctx, jetstream.StreamConfig{
		Name:     c.cfg.Prefix,
		Subjects: []string{c.cfg.Prefix + ".>"},
	})
	return err
}

// ensureConsumer creates the durable push consumer that a queue subscription
// binds to, if it doesn't exist yet. If nats.go creates the consumer while
// subscribing, it also deletes it when that subscription is drained, which
// stops delivery to every other subscriber in the queue group. Creating it
// here means no subscriber owns it.
func (c *cloudEventsNatsAdapter) ensureConsumer(ctx context.Context, subject string, name string) error {
	conn, err := nats.Connect(c.cfg.URL)
	if err != nil {
		return err
	}
	defer conn.Close()
	js, err := jetstream.New(conn)
	if err != nil {
		return err
	}
	// Consumers created by nats.go have a random deliver subject. Keep using
	// an existing consumer rather than trying to update it.
	_, err = js.PushConsumer(ctx, c.cfg.Prefix, name)
	if err == nil || !errors.Is(err, jetstream.ErrConsumerNotFound) {
		return err
	}
	return createConsumer(ctx, js, c.cfg.Prefix, subject, name)
}

func createConsumer(ctx context.Context, js jetstream.JetStream, stream string, subject string, name string) error {
	// The config matches what nats.go creates for a queue subscription, except
	// for the deliver subject, which is fixed so that concurrent creation
	// requests from several processes are identical and all succeed.
	_, err := js.CreatePushConsumer(ctx, stream, jetstream.ConsumerConfig{
		Durable: name,
		// Deployments using NATS subject permissions need to allow `_minder.>`
		// in addition to `_INBOX.>`.
		DeliverSubject: "_minder.deliver." + name,
		DeliverGroup:   name,
		FilterSubject:  subject,
		DeliverPolicy:  jetstream.DeliverAllPolicy,
		AckPolicy:      jetstream.AckExplicitPolicy,
		ReplayPolicy:   jetstream.ReplayInstantPolicy,
	})
	if errors.Is(err, jetstream.ErrConsumerExists) {
		// Another process created it between our lookup and create.
		_, err = js.PushConsumer(ctx, stream, name)
	}
	return err
}

// Subscribe implements message.Subscriber.
func (c *cloudEventsNatsAdapter) Subscribe(ctx context.Context, topic string) (<-chan *message.Message, error) {
	subject := fmt.Sprintf("%s.%s", c.cfg.Prefix, topic)
	// consumer names cannot contain "."
	queueConsumer := strings.ReplaceAll(subject, ".", "-")

	state, err := c.ensureTopic(ctx, subject, queueConsumer, true)
	if err != nil {
		return nil, err
	}

	out := make(chan *message.Message)
	go func() {
		err = state.ceClient.StartReceiver(ctx, convertCloudEventToMessage(out))
		if err != nil {
			zerolog.Ctx(ctx).Error().Err(err).Str("topic", subject).Msg("Error subscribing to topic")
		}
	}()
	return out, err
}

func convertCloudEventToMessage(outChan chan *message.Message) func(ctx context.Context, event cloudevents.Event) error {
	return func(ctx context.Context, event cloudevents.Event) error {
		msg := message.NewMessage(event.ID(), event.Data())
		msg.SetContext(ctx)
		// Add some extra message metadata from the CloudEvent
		msg.Metadata.Set("ce-id", event.ID())
		msg.Metadata.Set("ce-source", event.Source())
		msg.Metadata.Set("ce-type", event.Type())
		msg.Metadata.Set("ce-subject", event.Subject())
		msg.Metadata.Set("ce-time", event.Time().String())
		msg.Metadata.Set("ce-datacontenttype", event.DataContentType())
		msg.Metadata.Set("ce-schemaurl", event.DataSchema())

		for k, v := range event.Extensions() {
			// Strip "minder" prefix from metadata keys if present
			// The prefix avoids collision on keys like "type"
			k = strings.TrimPrefix(k, "minder")
			// Undo the transformation from 228 in sendEvent
			k = strings.ReplaceAll(k, "0", "_")
			msg.Metadata.Set(k, fmt.Sprintf("%s", v))
		}

		outChan <- msg
		return nil
	}
}

// Publish implements message.Publisher.
func (c *cloudEventsNatsAdapter) Publish(topic string, messages ...*message.Message) error {
	ctx := context.Background()
	subject := fmt.Sprintf("%s.%s", c.cfg.Prefix, topic)

	state, err := c.ensureTopic(ctx, subject, "sender", false)
	if err != nil {
		return fmt.Errorf("error creating topic %q: %w", subject, err)
	}

	for _, msg := range messages {
		err := sendEvent(ctx, subject, state.ceClient, msg)
		if err != nil {
			return fmt.Errorf("error sending event to %q: %w", subject, err)
		}
	}
	return nil
}

func sendEvent(
	ctx context.Context, eventType string, ceClient cloudevents.Client, msg *message.Message) error {
	event := cloudevents.NewEvent()
	event.SetID(msg.UUID)
	event.SetType(eventType)
	event.SetSource("minder") // The system which generated the event.  The Minder URL would be nice here.
	// The subject is the entity the event is about.  Some messages (e.g. app installations)
	// have no entity; CloudEvents treats an empty subject as unset, which is spec-compliant.
	if entityID := msg.Metadata.Get(entities.EntityIDEventKey); entityID != "" {
		event.SetSubject(entityID)
	}

	// All our current payloads are encoded JSON; we need to unmarshal
	payload := map[string]any{}
	if err := json.Unmarshal(msg.Payload, &payload); err != nil {
		return fmt.Errorf("error unmarshalling payload: %w", err)
	}

	err := event.SetData("application/json", payload)
	if err != nil {
		return err
	}
	for k, v := range msg.Metadata {
		// CloudEvents does not allow "_" or "-" in attribute keys, only A-Z, a-z, 0-9.
		ceKey := strings.ReplaceAll(k, "_", "0")
		event.SetExtension("minder"+ceKey, v)
	}

	return ceClient.Send(ctx, event)
}
