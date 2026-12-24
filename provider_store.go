package p2p

import (
	"bytes"
	"cmp"
	"container/list"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"path"
	"slices"
	"strings"
	"sync"

	ds "github.com/ipfs/go-datastore"
	dsq "github.com/ipfs/go-datastore/query"
	"github.com/libp2p/go-libp2p-kad-dht/records"
)

var errNotProviderRecordKey = errors.New("not a provider record key")

// providerRecordStore is the in-memory datastore behind the DHT's provider
// manager. It holds only provider records, under keys of the form
// /providers/<DHT key>/<provider>, and limits how many it holds, in total and
// per provider. kad-dht's default datastore is a map without limits, and any
// peer on the DHT can add records to it.
//
// Over a limit the record written longest ago is evicted. Writing a record that
// is already held refreshes it, which makes it the newest.
//
// Stored values are replaced and never written in place, so Get and Query hand
// them out without copying. It is safe for concurrent use.
type providerRecordStore struct {
	maxRecords int
	maxPerPeer int

	mu sync.Mutex
	// byKey indexes records by DHT key and then by provider, so a lookup of one
	// key reads only that key's records.
	byKey map[string]map[string]*providerRecord
	// byAge holds every record and byPeer each provider's records, as
	// *providerRecord, oldest write first.
	byAge  *list.List
	byPeer map[string]*list.List
}

// newProviderRecordStore returns an empty store. A zero limit means the default.
func newProviderRecordStore(maxRecords, maxPerPeer int) *providerRecordStore {
	return &providerRecordStore{
		maxRecords: cmp.Or(maxRecords, defaultDHTMaxProviderRecords),
		maxPerPeer: cmp.Or(maxPerPeer, defaultDHTMaxProviderRecordsPerPeer),
		byKey:      make(map[string]map[string]*providerRecord),
		byAge:      list.New(),
		byPeer:     make(map[string]*list.List),
	}
}

type providerRecord struct {
	key     string
	value   []byte
	age     *list.Element // in providerRecordStore.byAge
	peerAge *list.Element // in the provider's byPeer list
}

var _ ds.Batching = (*providerRecordStore)(nil)

// Put stores a provider record and evicts whatever that puts over a limit. A key
// of any other form is an error.
func (s *providerRecordStore) Put(_ context.Context, key ds.Key, value []byte) error {
	if _, _, ok := splitProviderKey(key.String()); !ok {
		return fmt.Errorf("%w: %s", errNotProviderRecordKey, key)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.putLocked(key.String(), bytes.Clone(value))

	return nil
}

// Get returns the value of one record, or ds.ErrNotFound.
func (s *providerRecordStore) Get(_ context.Context, key ds.Key) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if rec := s.lookupLocked(key.String()); rec != nil {
		return rec.value, nil
	}

	return nil, ds.ErrNotFound
}

// Has reports whether the record is held.
func (s *providerRecordStore) Has(_ context.Context, key ds.Key) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.lookupLocked(key.String()) != nil, nil
}

// GetSize returns the length of one record's value, or ds.ErrNotFound.
func (s *providerRecordStore) GetSize(_ context.Context, key ds.Key) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if rec := s.lookupLocked(key.String()); rec != nil {
		return len(rec.value), nil
	}

	return -1, ds.ErrNotFound
}

// Delete removes one record. Removing one that is not held is not an error.
func (s *providerRecordStore) Delete(_ context.Context, key ds.Key) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deleteLocked(key.String())

	return nil
}

// Query answers from a snapshot taken under the lock, so records can be deleted
// while the results are read, as the provider manager does.
func (s *providerRecordStore) Query(_ context.Context, q dsq.Query) (dsq.Results, error) {
	return dsq.NaiveQueryApply(q, dsq.ResultsWithEntries(q, s.snapshot(q))), nil
}

// Sync does nothing: there is nothing to flush.
func (s *providerRecordStore) Sync(context.Context, ds.Key) error { return nil }

// Close does nothing: the records go when the store is collected.
func (s *providerRecordStore) Close() error { return nil }

// Batch returns a batch that is applied under one lock acquisition.
func (s *providerRecordStore) Batch(context.Context) (ds.Batch, error) {
	return &providerRecordBatch{store: s, ops: make(map[string]providerRecordOp)}, nil
}

// recordCount returns the number of records held.
func (s *providerRecordStore) recordCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.byAge.Len()
}

// commit applies a batch: the deletes, then the puts in the order their records
// were written. The provider manager fills a batch in random order, and
// eviction goes by the order records arrive here.
func (s *providerRecordStore) commit(ops map[string]providerRecordOp) {
	s.mu.Lock()
	defer s.mu.Unlock()

	puts := make([]string, 0, len(ops))

	for key, op := range ops {
		if op.isDelete {
			s.deleteLocked(key)
		} else {
			puts = append(puts, key)
		}
	}

	slices.SortFunc(puts, func(a, b string) int {
		return cmp.Compare(recordTime(ops[a].value), recordTime(ops[b].value))
	})

	for _, key := range puts {
		s.putLocked(key, ops[key].value)
	}
}

// putLocked stores a record under a key that splitProviderKey accepts.
func (s *providerRecordStore) putLocked(key string, value []byte) {
	dhtKey, provider, _ := splitProviderKey(key)

	if rec := s.byKey[dhtKey][provider]; rec != nil {
		rec.value = value
		s.byAge.MoveToBack(rec.age)
		s.byPeer[provider].MoveToBack(rec.peerAge)

		return
	}

	providers := s.byKey[dhtKey]
	if providers == nil {
		providers = make(map[string]*providerRecord)
		s.byKey[dhtKey] = providers
	}

	peerRecords := s.byPeer[provider]
	if peerRecords == nil {
		peerRecords = list.New()
		s.byPeer[provider] = peerRecords
	}

	rec := &providerRecord{key: key, value: value}
	rec.age = s.byAge.PushBack(rec)
	rec.peerAge = peerRecords.PushBack(rec)
	providers[provider] = rec

	if peerRecords.Len() > s.maxPerPeer {
		s.evictOldestLocked(peerRecords)
	}

	if s.byAge.Len() > s.maxRecords {
		s.evictOldestLocked(s.byAge)
	}
}

func (s *providerRecordStore) evictOldestLocked(records *list.List) {
	if rec, ok := records.Front().Value.(*providerRecord); ok {
		s.deleteLocked(rec.key)
	}
}

func (s *providerRecordStore) lookupLocked(key string) *providerRecord {
	dhtKey, provider, ok := splitProviderKey(key)
	if !ok {
		return nil
	}

	return s.byKey[dhtKey][provider]
}

// deleteLocked removes a record from every index, dropping the index entries it
// leaves empty.
func (s *providerRecordStore) deleteLocked(key string) {
	rec := s.lookupLocked(key)
	if rec == nil {
		return
	}

	dhtKey, provider, _ := splitProviderKey(key)

	s.byAge.Remove(rec.age)

	peerRecords := s.byPeer[provider]
	peerRecords.Remove(rec.peerAge)

	if peerRecords.Len() == 0 {
		delete(s.byPeer, provider)
	}

	delete(s.byKey[dhtKey], provider)

	if len(s.byKey[dhtKey]) == 0 {
		delete(s.byKey, dhtKey)
	}
}

// snapshot copies the entries a query can match: one DHT key's records when the
// prefix names a key, and every record otherwise. NaiveQueryApply then does the
// exact matching.
func (s *providerRecordStore) snapshot(q dsq.Query) []dsq.Entry {
	s.mu.Lock()
	defer s.mu.Unlock()

	var entries []dsq.Entry

	add := func(rec *providerRecord) {
		entry := dsq.Entry{Key: rec.key, Size: len(rec.value)}
		if !q.KeysOnly {
			entry.Value = rec.value
		}

		entries = append(entries, entry)
	}

	if dhtKey, ok := queriedDHTKey(q.Prefix); ok {
		for _, rec := range s.byKey[dhtKey] {
			add(rec)
		}

		return entries
	}

	for e := s.byAge.Front(); e != nil; e = e.Next() {
		if rec, ok := e.Value.(*providerRecord); ok {
			add(rec)
		}
	}

	return entries
}

// queriedDHTKey returns the DHT key a query prefix is confined to, if it is
// confined to one. It cleans the prefix as dsq.NaiveQueryApply does.
func queriedDHTKey(prefix string) (string, bool) {
	rest, ok := strings.CutPrefix(path.Clean("/"+prefix), records.ProvidersKeyPrefix)
	if !ok {
		return "", false
	}

	dhtKey, _, _ := strings.Cut(rest, "/")

	return dhtKey, true
}

// splitProviderKey splits /providers/<DHT key>/<provider> into its two parts.
func splitProviderKey(key string) (dhtKey, provider string, ok bool) {
	rest, found := strings.CutPrefix(key, records.ProvidersKeyPrefix)
	if !found {
		return "", "", false
	}

	dhtKey, provider, found = strings.Cut(rest, "/")
	if !found || dhtKey == "" || provider == "" || strings.Contains(provider, "/") {
		return "", "", false
	}

	return dhtKey, provider, true
}

// recordTime decodes the write time kad-dht stores as a record's value. A value
// that does not decode sorts as the oldest.
func recordTime(value []byte) int64 {
	nsec, n := binary.Varint(value)
	if n <= 0 {
		return math.MinInt64
	}

	return nsec
}

// providerRecordOp is one buffered write of a batch.
type providerRecordOp struct {
	value    []byte
	isDelete bool
}

// providerRecordBatch buffers writes, keeping the last one for each key.
type providerRecordBatch struct {
	store *providerRecordStore
	ops   map[string]providerRecordOp
}

// Put buffers a provider record. A key of any other form is an error.
func (b *providerRecordBatch) Put(_ context.Context, key ds.Key, value []byte) error {
	if _, _, ok := splitProviderKey(key.String()); !ok {
		return fmt.Errorf("%w: %s", errNotProviderRecordKey, key)
	}

	b.ops[key.String()] = providerRecordOp{value: bytes.Clone(value)}

	return nil
}

// Delete buffers the removal of a record.
func (b *providerRecordBatch) Delete(_ context.Context, key ds.Key) error {
	b.ops[key.String()] = providerRecordOp{isDelete: true}

	return nil
}

// Commit applies the buffered writes to the store.
func (b *providerRecordBatch) Commit(context.Context) error {
	b.store.commit(b.ops)

	return nil
}

// noProviderCache is a records.Cache that keeps nothing. The provider manager's
// own cache holds whole provider sets, which grow as records arrive without
// regard to the store's limits and go on serving records the store has
// evicted. A lookup reads only its own key's records from the store, so its cost
// grows with the number of providers of that key.
type noProviderCache struct{}

func (noProviderCache) Add(_, _ any) bool              { return false }
func (noProviderCache) Get(any) (any, bool)            { return nil, false }
func (noProviderCache) Contains(any) bool              { return false }
func (noProviderCache) Peek(any) (any, bool)           { return nil, false }
func (noProviderCache) Remove(any) bool                { return false }
func (noProviderCache) RemoveOldest() (any, any, bool) { return nil, nil, false }
func (noProviderCache) GetOldest() (any, any, bool)    { return nil, nil, false }
func (noProviderCache) Keys() []any                    { return nil }
func (noProviderCache) Len() int                       { return 0 }
func (noProviderCache) Purge() {
	// Nothing is kept, so there is nothing to drop.
}
func (noProviderCache) Resize(int) int { return 0 }
