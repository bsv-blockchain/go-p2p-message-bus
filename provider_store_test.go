package p2p

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	ds "github.com/ipfs/go-datastore"
	dsq "github.com/ipfs/go-datastore/query"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// recordKey builds a provider record's datastore key.
func recordKey(dhtKey, provider string) ds.Key {
	return ds.NewKey("/providers/" + dhtKey + "/" + provider)
}

// timeValue encodes a write time as kad-dht stores it.
func timeValue(t time.Time) []byte {
	return binary.AppendVarint(nil, t.UnixNano())
}

func putRecord(t *testing.T, s *providerRecordStore, dhtKey, provider string) {
	t.Helper()
	require.NoError(t, s.Put(t.Context(), recordKey(dhtKey, provider), timeValue(time.Now())))
}

// heldKeys returns the keys of every record a query for prefix returns.
func heldKeys(t *testing.T, s *providerRecordStore, prefix string) []string {
	t.Helper()
	res, err := s.Query(t.Context(), dsq.Query{Prefix: prefix})
	require.NoError(t, err)
	entries, err := res.Rest()
	require.NoError(t, err)

	keys := make([]string, 0, len(entries))
	for _, e := range entries {
		keys = append(keys, e.Key)
	}

	return keys
}

// requireIndexesEmpty checks that nothing is left behind once every record has
// gone.
func requireIndexesEmpty(t *testing.T, s *providerRecordStore) {
	t.Helper()
	require.Zero(t, s.recordCount())
	require.Empty(t, s.byKey)
	require.Empty(t, s.byPeer)
}

func TestProviderRecordStoreLimits(t *testing.T) {
	type write struct{ dhtKey, provider string }

	tests := []struct {
		name       string
		maxRecords int
		maxPerPeer int
		writes     []write
		want       []string
	}{
		{
			name:       "per-peer limit evicts that peer's oldest",
			maxRecords: 10,
			maxPerPeer: 2,
			writes:     []write{{"k0", "other"}, {"k1", "p"}, {"k2", "p"}, {"k3", "p"}},
			want:       []string{"/providers/k0/other", "/providers/k2/p", "/providers/k3/p"},
		},
		{
			name:       "total limit evicts the oldest of all",
			maxRecords: 2,
			maxPerPeer: 10,
			writes:     []write{{"k", "a"}, {"k", "b"}, {"k", "c"}},
			want:       []string{"/providers/k/b", "/providers/k/c"},
		},
		{
			name:       "a refresh is not a new record",
			maxRecords: 2,
			maxPerPeer: 2,
			writes:     []write{{"k1", "p"}, {"k2", "p"}, {"k2", "p"}, {"k2", "p"}},
			want:       []string{"/providers/k1/p", "/providers/k2/p"},
		},
		{
			name:       "a refresh makes a record the newest in the store",
			maxRecords: 2,
			maxPerPeer: 10,
			writes:     []write{{"k", "a"}, {"k", "b"}, {"k", "a"}, {"k", "c"}},
			want:       []string{"/providers/k/a", "/providers/k/c"},
		},
		{
			name:       "a refresh makes a record the peer's newest",
			maxRecords: 10,
			maxPerPeer: 2,
			writes:     []write{{"k1", "p"}, {"k2", "p"}, {"k1", "p"}, {"k3", "p"}},
			want:       []string{"/providers/k1/p", "/providers/k3/p"},
		},
		{
			// The per-peer limit goes first, or the other peer's record would go
			// for a store that is only over its total for that moment.
			name:       "with both limits full the peer's own record goes",
			maxRecords: 2,
			maxPerPeer: 1,
			writes:     []write{{"k0", "other"}, {"k1", "p"}, {"k2", "p"}},
			want:       []string{"/providers/k0/other", "/providers/k2/p"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newProviderRecordStore(tt.maxRecords, tt.maxPerPeer)
			for _, w := range tt.writes {
				putRecord(t, s, w.dhtKey, w.provider)
			}

			assert.ElementsMatch(t, tt.want, heldKeys(t, s, "/providers/"))
			assert.Equal(t, len(tt.want), s.recordCount())
		})
	}
}

func TestProviderRecordStoreZeroLimitsMeanDefaults(t *testing.T) {
	s := newProviderRecordStore(0, 0)
	assert.Equal(t, 100_000, s.maxRecords)
	assert.Equal(t, 64, s.maxPerPeer)
}

// The provider manager fills a batch in random order, and the batch holds its
// writes in a map, so eviction within one batch has to follow the write times in
// the values.
func TestProviderRecordStoreBatchEvictsByWriteTime(t *testing.T) {
	tests := []struct {
		name       string
		maxRecords int
		maxPerPeer int
		provider   func(i int) string
	}{
		{name: "total limit", maxRecords: 5, maxPerPeer: 100, provider: func(i int) string { return fmt.Sprintf("p%d", i) }},
		{name: "per-peer limit", maxRecords: 100, maxPerPeer: 5, provider: func(int) string { return "p" }},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newProviderRecordStore(tt.maxRecords, tt.maxPerPeer)
			batch, err := s.Batch(t.Context())
			require.NoError(t, err)

			// Newest first, the opposite of the order they have to be applied in.
			start := time.Now()
			for i := 49; i >= 0; i-- {
				key := recordKey(fmt.Sprintf("k%d", i), tt.provider(i))
				require.NoError(t, batch.Put(t.Context(), key, timeValue(start.Add(time.Duration(i)*time.Millisecond))))
			}

			require.Zero(t, s.recordCount(), "nothing is stored before Commit")
			require.NoError(t, batch.Commit(t.Context()))

			want := make([]string, 0, 5)
			for i := 45; i < 50; i++ {
				want = append(want, recordKey(fmt.Sprintf("k%d", i), tt.provider(i)).String())
			}

			assert.ElementsMatch(t, want, heldKeys(t, s, "/providers/"))
		})
	}
}

func TestProviderRecordStoreBatchEvictsUndecodableValueFirst(t *testing.T) {
	s := newProviderRecordStore(1, 1)
	batch, err := s.Batch(t.Context())
	require.NoError(t, err)

	// Before 1970, so that reading the undecodable value as time zero is not enough.
	require.NoError(t, batch.Put(t.Context(), recordKey("k", "valid"), timeValue(time.Unix(-1, 0))))
	require.NoError(t, batch.Put(t.Context(), recordKey("k", "undecodable"), []byte{0x80}))
	require.NoError(t, batch.Commit(t.Context()))

	assert.Equal(t, []string{"/providers/k/valid"}, heldKeys(t, s, "/providers/"))
}

func TestProviderRecordStoreBatchDelete(t *testing.T) {
	s := newProviderRecordStore(0, 0)
	putRecord(t, s, "k", "a")
	putRecord(t, s, "k", "b")

	batch, err := s.Batch(t.Context())
	require.NoError(t, err)
	require.NoError(t, batch.Delete(t.Context(), recordKey("k", "a")))
	require.NoError(t, batch.Delete(t.Context(), recordKey("k", "missing")))
	require.NoError(t, batch.Commit(t.Context()))

	assert.Equal(t, []string{"/providers/k/b"}, heldKeys(t, s, "/providers/"))
}

func TestProviderRecordStoreQuery(t *testing.T) {
	s := newProviderRecordStore(0, 0)
	putRecord(t, s, "bar", "x")
	putRecord(t, s, "barbaz", "y")

	both := []string{"/providers/bar/x", "/providers/barbaz/y"}
	bar := []string{"/providers/bar/x"}

	tests := []struct {
		name   string
		prefix string
		want   []string
	}{
		{name: "one key does not match a longer one", prefix: "/providers/bar", want: bar},
		{name: "trailing slash", prefix: "/providers/bar/", want: bar},
		{name: "no leading slash", prefix: "providers/bar", want: bar},
		{name: "a whole record key has no children", prefix: "/providers/bar/x", want: []string{}},
		{name: "every provider record", prefix: "/providers/", want: both},
		{name: "no prefix", prefix: "", want: both},
		{name: "another namespace", prefix: "/other", want: []string{}},
		{name: "unknown key", prefix: "/providers/none", want: []string{}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.ElementsMatch(t, tt.want, heldKeys(t, s, tt.prefix))
		})
	}

	t.Run("a key's query copies only its records", func(t *testing.T) {
		assert.Len(t, s.snapshot(dsq.Query{Prefix: "/providers/bar"}), 1)
	})

	t.Run("values and sizes", func(t *testing.T) {
		for _, keysOnly := range []bool{false, true} {
			res, err := s.Query(t.Context(), dsq.Query{Prefix: "/providers/bar", KeysOnly: keysOnly})
			require.NoError(t, err)
			entries, err := res.Rest()
			require.NoError(t, err)
			require.Len(t, entries, 1)

			value, err := s.Get(t.Context(), recordKey("bar", "x"))
			require.NoError(t, err)
			assert.Equal(t, len(value), entries[0].Size)

			if keysOnly {
				assert.Nil(t, entries[0].Value)
			} else {
				assert.Equal(t, value, entries[0].Value)
			}
		}
	})
}

// The provider manager deletes expired entries while still reading the results
// of the query that found them.
func TestProviderRecordStoreDeleteDuringIteration(t *testing.T) {
	s := newProviderRecordStore(0, 0)
	for i := range 20 {
		putRecord(t, s, "k", fmt.Sprintf("p%d", i))
	}

	res, err := s.Query(t.Context(), dsq.Query{Prefix: "/providers/k"})
	require.NoError(t, err)

	seen := 0

	for {
		e, ok := res.NextSync()
		if !ok {
			break
		}

		require.NoError(t, e.Error)
		require.NoError(t, s.Delete(t.Context(), ds.RawKey(e.Key)))

		seen++
	}

	require.NoError(t, res.Close())
	assert.Equal(t, 20, seen)
	requireIndexesEmpty(t, s)
}

func TestProviderRecordStoreIndexesDoNotOutliveRecords(t *testing.T) {
	s := newProviderRecordStore(3, 2)
	for i := range 20 {
		putRecord(t, s, fmt.Sprintf("k%d", i), fmt.Sprintf("p%d", i))
	}

	require.Equal(t, 3, s.recordCount())
	require.Len(t, s.byKey, 3, "evicted records leave no key entry")
	require.Len(t, s.byPeer, 3, "evicted records leave no provider entry")

	for _, key := range heldKeys(t, s, "/providers/") {
		require.NoError(t, s.Delete(t.Context(), ds.RawKey(key)))
		require.NoError(t, s.Delete(t.Context(), ds.RawKey(key)), "a second Delete is not an error")
	}

	requireIndexesEmpty(t, s)
}

func TestProviderRecordStoreReads(t *testing.T) {
	s := newProviderRecordStore(0, 0)
	putRecord(t, s, "k", "p")

	held, missing := recordKey("k", "p"), recordKey("k", "other")

	has, err := s.Has(t.Context(), held)
	require.NoError(t, err)
	assert.True(t, has)

	size, err := s.GetSize(t.Context(), held)
	require.NoError(t, err)
	assert.Positive(t, size)

	has, err = s.Has(t.Context(), missing)
	require.NoError(t, err)
	assert.False(t, has)

	_, err = s.Get(t.Context(), missing)
	require.ErrorIs(t, err, ds.ErrNotFound)
	for _, key := range []ds.Key{missing, ds.NewKey("/other")} {
		size, err = s.GetSize(t.Context(), key)
		require.ErrorIs(t, err, ds.ErrNotFound)
		assert.Equal(t, -1, size)
	}

	// A refresh replaces the value, and the store keeps its own copy of what
	// either kind of write is given.
	batch, err := s.Batch(t.Context())
	require.NoError(t, err)

	writes := []struct {
		name  string
		write func([]byte) error
	}{
		{name: "Put", write: func(v []byte) error { return s.Put(t.Context(), held, v) }},
		{name: "batch Put", write: func(v []byte) error {
			if err := batch.Put(t.Context(), held, v); err != nil {
				return err
			}

			return batch.Commit(t.Context())
		}},
	}

	for i, w := range writes {
		written := timeValue(time.Unix(int64(i+1), 0))
		want := bytes.Clone(written)
		require.NoError(t, w.write(written), w.name)
		clear(written)

		got, err := s.Get(t.Context(), held)
		require.NoError(t, err, w.name)
		assert.Equal(t, want, got, w.name)
	}

	require.NoError(t, s.Sync(t.Context(), ds.NewKey("/")))
	require.NoError(t, s.Close())
}

func TestProviderRecordStoreRejectsOtherKeys(t *testing.T) {
	s := newProviderRecordStore(0, 0)
	batch, err := s.Batch(t.Context())
	require.NoError(t, err)

	for _, key := range []string{"/", "/providers", "/providers/k", "/providers/k/p/q", "/pk/k/p"} {
		require.ErrorIs(t, s.Put(t.Context(), ds.NewKey(key), timeValue(time.Now())), errNotProviderRecordKey, key)
		require.ErrorIs(t, batch.Put(t.Context(), ds.NewKey(key), timeValue(time.Now())), errNotProviderRecordKey, key)
	}

	// An empty DHT key. NewKey would clean it away.
	noDHTKey := ds.RawKey("/providers//p")
	require.ErrorIs(t, s.Put(t.Context(), noDHTKey, timeValue(time.Now())), errNotProviderRecordKey)
	require.ErrorIs(t, batch.Put(t.Context(), noDHTKey, timeValue(time.Now())), errNotProviderRecordKey)

	// No ds.Key can hold an empty provider, as both constructors refuse or strip
	// a trailing slash, so only the parser can be asked.
	_, _, ok := splitProviderKey("/providers/k/")
	require.False(t, ok, "an empty provider")

	require.NoError(t, batch.Commit(t.Context()))
	requireIndexesEmpty(t, s)
}

// churnProviderRecords makes every kind of call on the store, over and over.
func churnProviderRecords(ctx context.Context, s *providerRecordStore, worker int) error {
	for i := range 200 {
		key := recordKey(fmt.Sprintf("k%d", i%5), fmt.Sprintf("p%d", (worker+i)%12))
		putErr := s.Put(ctx, key, timeValue(time.Now()))

		batch, batchErr := s.Batch(ctx)
		if batchErr != nil {
			return batchErr
		}

		batchKey := recordKey(fmt.Sprintf("b%d", i), fmt.Sprintf("p%d", worker))
		stageErr := batch.Put(ctx, batchKey, timeValue(time.Now()))
		commitErr := batch.Commit(ctx)

		res, queryErr := s.Query(ctx, dsq.Query{Prefix: "/providers/"})
		if queryErr != nil {
			return queryErr
		}

		_, restErr := res.Rest()
		_, hasErr := s.Has(ctx, key)

		if err := errors.Join(putErr, stageErr, commitErr, restErr, hasErr, s.Delete(ctx, key)); err != nil {
			return err
		}
	}

	return nil
}

func TestProviderRecordStoreConcurrentUse(t *testing.T) {
	const workers = 8

	s := newProviderRecordStore(50, 10)
	errs := make(chan error, workers)

	var wg sync.WaitGroup

	for worker := range workers {
		wg.Go(func() { errs <- churnProviderRecords(t.Context(), s, worker) })
	}

	wg.Wait()

	for range workers {
		require.NoError(t, <-errs)
	}

	assert.LessOrEqual(t, s.recordCount(), 50)
}
