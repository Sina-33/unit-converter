// Package eventstream delivers mission execution events to browsers.
//
// The design point: PostgreSQL is the durable log and Redis is a low-latency
// notifier. A subscriber first replays from PostgreSQL, then follows Redis, and
// on every Redis message re-reads from PostgreSQL by sequence number rather
// than trusting the message body. That makes delivery gap-free even if Redis
// drops, reorders or duplicates a message — pub/sub guarantees none of those —
// and it means a Redis outage degrades to polling instead of losing events.
package eventstream

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/sina-33/agentos/services/api/internal/repo"
)

// Message is one event as delivered to a client.
type Message struct {
	Seq     int64
	Type    string
	Payload json.RawMessage
}

// Notifier reports that a mission may have new events. It carries no data:
// the sequence number is a hint, and the durable log is the truth.
type Notifier interface {
	// Subscribe returns a channel that receives a signal per notification and
	// a cleanup function. The channel is closed when ctx is done.
	Subscribe(ctx context.Context, missionID uuid.UUID) (<-chan struct{}, func())
}

// RedisNotifier fans out mission notifications from Redis pub/sub.
type RedisNotifier struct {
	client *redis.Client
	log    *slog.Logger
}

func NewRedisNotifier(client *redis.Client, log *slog.Logger) *RedisNotifier {
	return &RedisNotifier{client: client, log: log}
}

func ChannelFor(missionID uuid.UUID) string {
	return fmt.Sprintf("agentos:mission:%s:events", missionID)
}

func (n *RedisNotifier) Subscribe(ctx context.Context, missionID uuid.UUID) (<-chan struct{}, func()) {
	signals := make(chan struct{}, 1)
	sub := n.client.Subscribe(ctx, ChannelFor(missionID))

	go func() {
		defer close(signals)
		defer func() { _ = sub.Close() }()
		messages := sub.Channel()
		for {
			select {
			case <-ctx.Done():
				return
			case _, ok := <-messages:
				if !ok {
					return
				}
				// Non-blocking: a slow client must not stall the fan-out, and
				// a coalesced signal loses nothing because the reader always
				// catches up from the durable log.
				select {
				case signals <- struct{}{}:
				default:
				}
			}
		}
	}()

	return signals, func() { _ = sub.Close() }
}

// PollingNotifier is the fallback when Redis is unavailable. Slower, but the
// stream keeps working rather than going silent.
type PollingNotifier struct{ Interval time.Duration }

func (n *PollingNotifier) Subscribe(ctx context.Context, _ uuid.UUID) (<-chan struct{}, func()) {
	interval := n.Interval
	if interval <= 0 {
		interval = 2 * time.Second
	}
	signals := make(chan struct{}, 1)
	ticker := time.NewTicker(interval)

	go func() {
		defer close(signals)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				select {
				case signals <- struct{}{}:
				default:
				}
			}
		}
	}()
	return signals, func() {}
}

// Reader streams a mission's events in order, starting after afterSeq.
type Reader struct {
	events   *repo.EventRepo
	notifier Notifier
	log      *slog.Logger
	//: Safety net for a missed notification: re-check even when nothing
	//: signalled, so a stream can never stall indefinitely.
	MaxIdle time.Duration
}

func NewReader(events *repo.EventRepo, notifier Notifier, log *slog.Logger) *Reader {
	return &Reader{events: events, notifier: notifier, log: log, MaxIdle: 15 * time.Second}
}

// Stream yields events until the context ends or isDone reports the mission has
// finished and everything has been delivered.
func (r *Reader) Stream(
	ctx context.Context,
	workspaceID, missionID uuid.UUID,
	afterSeq int64,
	emit func(Message) error,
	isDone func(context.Context) (bool, error),
) error {
	signals, cancel := r.notifier.Subscribe(ctx, missionID)
	defer cancel()

	drain := func() (int64, error) {
		for {
			batch, err := r.events.Since(ctx, workspaceID, missionID, afterSeq, 200)
			if err != nil {
				return afterSeq, err
			}
			for _, e := range batch {
				payload := e.Payload
				if len(payload) == 0 {
					payload = json.RawMessage(`{}`)
				}
				if err := emit(Message{Seq: e.Seq, Type: e.Type, Payload: payload}); err != nil {
					return afterSeq, err
				}
				afterSeq = e.Seq
			}
			// A short page means the log is caught up.
			if len(batch) < 200 {
				return afterSeq, nil
			}
		}
	}

	// Replay history before following live, so a reconnecting client never
	// sees a gap between what it missed and what comes next.
	if _, err := drain(); err != nil {
		return err
	}
	if done, err := r.finished(ctx, isDone, missionID, afterSeq); err != nil {
		return err
	} else if done {
		return nil
	}

	idle := time.NewTimer(r.MaxIdle)
	defer idle.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()

		case _, ok := <-signals:
			if !ok {
				// The notifier stopped; drain once more so nothing already
				// written is lost, then finish.
				_, err := drain()
				return err
			}
		case <-idle.C:
		}

		if _, err := drain(); err != nil {
			return err
		}
		if done, err := r.finished(ctx, isDone, missionID, afterSeq); err != nil {
			return err
		} else if done {
			return nil
		}

		idle.Reset(r.MaxIdle)
	}
}

// finished reports whether the mission is over AND every event has been sent.
// Both conditions matter: closing on status alone would truncate the final
// events, which is exactly when the user is watching.
func (r *Reader) finished(
	ctx context.Context,
	isDone func(context.Context) (bool, error),
	missionID uuid.UUID,
	deliveredSeq int64,
) (bool, error) {
	done, err := isDone(ctx)
	if err != nil || !done {
		return false, err
	}
	latest, err := r.events.LatestSeq(ctx, missionID)
	if err != nil {
		return false, err
	}
	return deliveredSeq >= latest, nil
}
