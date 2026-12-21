package p2p

import (
	"context"
	"fmt"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p"
	pubsub "github.com/libp2p/go-libp2p-pubsub"
	pb "github.com/libp2p/go-libp2p-pubsub/pb"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/stretchr/testify/require"
)

const (
	joinWait = 10 * time.Second
	joinTick = 5 * time.Millisecond
)

// parkingFilter is a pubsub subscription filter that parks the first
// CanSubscribe call. pubsub's Join calls CanSubscribe in the caller's
// goroutine before anything else, so the first Join caller stops there until
// release is called, and every later Join caller passes straight through.
type parkingFilter struct {
	parked      atomic.Bool
	reject      atomic.Bool
	releaseOnce sync.Once
	entered     chan struct{}
	gate        chan struct{}
}

func newParkingFilter() *parkingFilter {
	return &parkingFilter{entered: make(chan struct{}), gate: make(chan struct{})}
}

func (f *parkingFilter) CanSubscribe(string) bool {
	if f.parked.CompareAndSwap(false, true) {
		close(f.entered)
		<-f.gate
	}

	return !f.reject.Load()
}

func (f *parkingFilter) FilterIncomingSubscriptions(_ peer.ID, subs []*pb.RPC_SubOpts) ([]*pb.RPC_SubOpts, error) {
	return subs, nil
}

// release lets the parked call continue. It is safe to call more than once.
func (f *parkingFilter) release() {
	f.releaseOnce.Do(func() { close(f.gate) })
}

// joinHarness is a client whose pubsub is replaced by a stand-in GossipSub
// with a parkingFilter, so a test can hold the first Join of a topic open
// while a second caller runs.
//
// The stand-in signs messages with its own host, whose ID differs from the
// client's, so the client does not skip its own published messages as
// self-authored. One client can therefore prove a subscription is live by
// publishing and receiving.
//
// The stand-in has its own context and outlives client.Close, so a test can
// see whether Close left a topic joined.
type joinHarness struct {
	t      *testing.T
	c      *client
	topic  string
	filter *parkingFilter
	pubsub *pubsub.PubSub
	probes *atomic.Int64
}

func newJoinHarness(t *testing.T, topic string) *joinHarness {
	t.Helper()

	privKey, err := GeneratePrivateKey()
	require.NoError(t, err)

	logs := &captureLogger{}

	cl, err := NewClient(Config{Name: "join-race", PrivateKey: privKey, DHTMode: dhtModeOff, Logger: logs})
	require.NoError(t, err)

	t.Cleanup(func() {
		_ = cl.Close()

		if t.Failed() {
			t.Logf("--- client logs ---\n%s", logs.String())
		}
	})

	c := cl.(*client)

	standInHost, err := libp2p.New(libp2p.NoListenAddrs)
	require.NoError(t, err)
	t.Cleanup(func() { _ = standInHost.Close() })

	standInCtx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	filter := newParkingFilter()

	ps, err := pubsub.NewGossipSub(standInCtx, standInHost, pubsub.WithSubscriptionFilter(filter))
	require.NoError(t, err)

	// Registered last so it runs first: a failed assertion never leaves a
	// goroutine parked in the filter.
	t.Cleanup(filter.release)

	c.pubsub = ps

	return &joinHarness{t: t, c: c, topic: topic, filter: filter, pubsub: ps, probes: &atomic.Int64{}}
}

// joinCall is one Subscribe or Publish call started by the harness.
type joinCall struct {
	h *joinHarness
	// done is closed once a Publish has returned; err is set before that.
	done chan struct{}
	err  error
	// ch is the channel a Subscribe returned.
	ch <-chan Message
}

func (h *joinHarness) subscribe() *joinCall {
	return &joinCall{h: h, ch: h.c.Subscribe(h.topic)}
}

func (h *joinHarness) publish() *joinCall {
	call := &joinCall{h: h, done: make(chan struct{})}

	go func() {
		defer close(call.done)
		call.err = h.c.Publish(context.Background(), h.topic, []byte("first"))
	}()

	return call
}

// finishedJoin reports whether the call is already past its join: a Publish
// has returned, or a Subscribe has stored its subscription.
func (j *joinCall) finishedJoin() bool {
	if j.done != nil {
		select {
		case <-j.done:
			return true
		default:
			return false
		}
	}

	j.h.c.mu.RLock()
	defer j.h.c.mu.RUnlock()

	_, ok := j.h.c.subs[j.h.topic]

	return ok
}

// wait blocks until a Publish has returned. A Subscribe has nothing to wait for.
func (j *joinCall) wait() {
	if j.done == nil {
		return
	}

	select {
	case <-j.done:
	case <-time.After(joinWait):
		j.h.t.Fatal("Publish did not return after the parked Join was released")
	}
}

// hasTopic reports whether the client holds the topic in c.topics.
func (h *joinHarness) hasTopic() bool {
	h.c.mu.RLock()
	defer h.c.mu.RUnlock()

	_, ok := h.c.topics[h.topic]

	return ok
}

// blockedOnJoinLock reports whether a goroutine is parked acquiring the
// mutex inside joinedTopic.
func blockedOnJoinLock() bool {
	buf := make([]byte, 1<<16)

	for {
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			buf = buf[:n]
			break
		}

		buf = make([]byte, 2*len(buf))
	}

	for _, goroutine := range strings.Split(string(buf), "\n\n") {
		if strings.Contains(goroutine, "(*client).joinedTopic") && strings.Contains(goroutine, "sync.(*Mutex).Lock") {
			return true
		}
	}

	return false
}

// parkFirst runs first, waits until its Join is parked in the filter, runs
// second, and waits until second is either past its own join (the old code,
// which lets a second Join run alongside the parked one) or blocked on the
// join lock. It then releases the parked Join.
func (h *joinHarness) parkFirst(first, second func() *joinCall) (*joinCall, *joinCall) {
	h.t.Helper()

	a := first()
	h.awaitParked()

	b := second()
	require.Eventually(h.t, func() bool { return b.finishedJoin() || blockedOnJoinLock() },
		joinWait, joinTick, "second caller neither finished its join nor blocked on the join lock")

	h.filter.release()

	return a, b
}

// awaitParked waits until a caller is parked in the filter.
func (h *joinHarness) awaitParked() {
	h.t.Helper()

	select {
	case <-h.filter.entered:
	case <-time.After(joinWait):
		h.t.Fatal("no Join reached the filter")
	}
}

// requireReceive publishes a probe until every channel has received it. It
// fails if any channel is closed first or the bound passes.
func (h *joinHarness) requireReceive(what string, chans ...<-chan Message) {
	h.t.Helper()

	payload := "probe-" + strconv.FormatInt(h.probes.Add(1), 10)
	pending := slices.Clone(chans)
	deadline := time.After(joinWait)
	tick := time.NewTicker(20 * time.Millisecond)

	defer tick.Stop()

	for {
		require.NoError(h.t, h.c.Publish(context.Background(), h.topic, []byte(payload)), what)

		for i := 0; i < len(pending); {
			got, open := drainFor(pending[i], payload)
			if !open {
				h.t.Fatalf("%s: a subscription channel closed before it received the message", what)
			}

			if got {
				pending = slices.Delete(pending, i, i+1)
				continue
			}

			i++
		}

		if len(pending) == 0 {
			return
		}

		select {
		case <-tick.C:
		case <-deadline:
			h.t.Fatalf("%s: %d channel(s) did not receive the message", what, len(pending))
		}
	}
}

// drainFor reads ch without blocking. got reports whether it saw payload;
// open is false when ch is closed.
func drainFor(ch <-chan Message, payload string) (got, open bool) {
	for {
		select {
		case msg, ok := <-ch:
			if !ok {
				return got, false
			}

			if string(msg.Data) == payload {
				got = true
			}
		default:
			return got, true
		}
	}
}

// requireClosed waits for ch to be closed.
func requireClosed(t *testing.T, ch <-chan Message, what string) {
	t.Helper()

	timeout := time.After(joinWait)

	for {
		select {
		case _, ok := <-ch:
			if !ok {
				return
			}
		case <-timeout:
			t.Fatalf("%s: channel was not closed", what)
		}
	}
}

// requireTopicFree asserts that the client dropped the topic and that the
// stand-in pubsub can join it, so the client left no joined topic behind.
func (h *joinHarness) requireTopicFree() {
	h.t.Helper()

	require.False(h.t, h.hasTopic(), "client must not keep a topic after Close")

	topic, err := h.pubsub.Join(h.topic)
	require.NoError(h.t, err, "the topic must not be left joined on the pubsub")
	require.NoError(h.t, topic.Close())
}

// TestTopicJoinRace holds the first Join of a new topic open and starts a
// second caller on the same topic. Whichever way round, both callers must
// succeed and every subscription must stay live.
func TestTopicJoinRace(t *testing.T) {
	type call func(*joinHarness) *joinCall

	subscribe := func(h *joinHarness) *joinCall { return h.subscribe() }
	publish := func(h *joinHarness) *joinCall { return h.publish() }

	tests := []struct {
		name          string
		first, second call
	}{
		{"subscribe parked, publish second", subscribe, publish},
		{"publish parked, subscribe second", publish, subscribe},
		{"two subscribes", subscribe, subscribe},
		{"two publishes", publish, publish},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newJoinHarness(t, "join-race-topic")

			a, b := h.parkFirst(func() *joinCall { return tt.first(h) }, func() *joinCall { return tt.second(h) })

			var chans []<-chan Message

			for _, call := range []*joinCall{a, b} {
				call.wait()

				if call.done != nil {
					require.NoError(t, call.err, "Publish must not fail because another caller joined the topic")
				} else {
					chans = append(chans, call.ch)
				}
			}

			if len(chans) > 0 {
				h.requireReceive("after both callers returned", chans...)
			}
		})
	}
}

// TestTopicJoinCloseDuringPublish covers a Join that succeeds after Close: the
// stand-in outlives the client, so the parked Join is not cancelled. The Publish
// must fail with ErrClientClosed and leave no topic behind. On the client's own
// pubsub, Close can cancel the Join instead, and Publish then returns that error.
func TestTopicJoinCloseDuringPublish(t *testing.T) {
	h := newJoinHarness(t, "join-close-publish")

	p := h.publish()
	h.awaitParked()

	require.NoError(t, h.c.Close())
	h.filter.release()
	p.wait()

	require.Error(t, p.err)
	require.ErrorIs(t, p.err, ErrClientClosed)
	h.requireTopicFree()
}

// TestTopicJoinCloseDuringSubscribe closes the client while a Subscribe is
// parked in Join. The channel must end closed and no topic may be left behind.
func TestTopicJoinCloseDuringSubscribe(t *testing.T) {
	h := newJoinHarness(t, "join-close-subscribe")

	ch := h.c.Subscribe(h.topic)
	h.awaitParked()

	// Close waits about a second for the parked reader before it gives up.
	require.NoError(t, h.c.Close())
	h.filter.release()

	requireClosed(t, ch, "Subscribe parked in Join when the client closed")
	h.requireTopicFree()
}

// TestPublishToJoinedTopicDuringJoin parks the Join of one topic and checks
// that publishing to an already joined topic does not wait behind it.
func TestPublishToJoinedTopicDuringJoin(t *testing.T) {
	h := newJoinHarness(t, "joined-topic")

	// Let the first Join through, then arm the filter again.
	h.filter.parked.Store(true)
	require.NoError(t, h.c.Publish(context.Background(), h.topic, []byte("first")))
	h.filter.parked.Store(false)

	other := *h
	other.topic = "parked-topic"

	parked := other.publish()
	h.awaitParked()

	// The bound in wait is only a failure limit.
	joined := h.publish()
	joined.wait()
	require.NoError(t, joined.err)

	h.filter.release()
	parked.wait()
	require.NoError(t, parked.err)
}

// TestFailedJoinIsNotStored checks that a rejected Join stores no topic and
// that a later Publish to the same topic can still join it.
func TestFailedJoinIsNotStored(t *testing.T) {
	h := newJoinHarness(t, "rejected-topic")
	h.filter.release()
	h.filter.reject.Store(true)

	// joinedTopic is called directly so a stored nil topic fails the test
	// here instead of panicking in Publish.
	topic, err := h.c.joinedTopic(h.topic)
	require.Error(t, err)
	require.Nil(t, topic)
	require.False(t, h.hasTopic(), "a failed Join must not be stored")
	require.Error(t, h.c.Publish(context.Background(), h.topic, []byte("rejected")))

	h.filter.reject.Store(false)
	require.NoError(t, h.c.Publish(context.Background(), h.topic, []byte("accepted")))
	require.True(t, h.hasTopic())
}

// TestPublishNewTopicAfterClose publishes to a topic the client never joined,
// after Close, on the client's own pubsub.
func TestPublishNewTopicAfterClose(t *testing.T) {
	privKey, err := GeneratePrivateKey()
	require.NoError(t, err)

	cl, err := NewClient(Config{Name: testPeerName, PrivateKey: privKey, DHTMode: dhtModeOff})
	require.NoError(t, err)
	require.NoError(t, cl.Close())

	require.ErrorIs(t, cl.Publish(context.Background(), "late-topic", []byte("late")), ErrClientClosed)
}

// TestTopicJoinStress has Subscribe and Publish calls on several new topics
// start together. It is not forced into an ordering: it is there for the race
// detector, and checks that every Publish returns nil and no channel closes
// before the client does.
func TestTopicJoinStress(t *testing.T) {
	const (
		topics     = 4
		subscribes = 8
		publishes  = 8
	)

	h := newJoinHarness(t, "unused")
	h.filter.release()

	var (
		start sync.WaitGroup
		wg    sync.WaitGroup
		mu    sync.Mutex
		chans = make(map[string][]<-chan Message)
		errs  []error
	)

	start.Add(1)

	for i := 0; i < topics; i++ {
		topic := fmt.Sprintf("stress-topic-%d", i)

		for range subscribes {
			wg.Add(1)

			go func() {
				defer wg.Done()
				start.Wait()

				ch := h.c.Subscribe(topic)

				mu.Lock()
				chans[topic] = append(chans[topic], ch)
				mu.Unlock()
			}()
		}

		for range publishes {
			wg.Add(1)

			go func() {
				defer wg.Done()
				start.Wait()

				if err := h.c.Publish(context.Background(), topic, []byte("stress")); err != nil {
					mu.Lock()
					errs = append(errs, err)
					mu.Unlock()
				}
			}()
		}
	}

	start.Done()
	wg.Wait()

	require.Empty(t, errs, "every Publish must succeed")

	for topic, topicChans := range chans {
		th := *h
		th.topic = topic

		th.requireReceive(topic, topicChans...)
	}

	require.NoError(t, h.c.Close())

	for topic, topicChans := range chans {
		for _, ch := range topicChans {
			requireClosed(t, ch, topic)
		}
	}
}
