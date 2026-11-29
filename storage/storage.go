package storage

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/gob"
	"errors"
	"fmt"
	"log"
	"reflect"
	"slices"
	"time"

	"github.com/eldelto/core/internal/collections"
	"github.com/google/uuid"
	"go.etcd.io/bbolt"
)

var ErrNotFound = errors.New("not found")

func init() {
	gob.Register(time.Time{})
	gob.Register(uuid.UUID{})

	// TODO: Start somewhere else?
	go cdcFanout()
}

func itob(v uint64) []byte {
	b := make([]byte, 8)
	binary.BigEndian.PutUint64(b, v)
	return b
}

// TODO: Type the commit functions data argument?
type PreCommitFunc func(tx WriteTx, bucket string, old, new Storable) error
type PostCommitFunc func(bucket string, changes []Storable)

type Bucket struct {
	Name            string
	Retention       time.Duration
	KeepRevisions   uint
	PreCommitFuncs  []PreCommitFunc
	PostCommitFuncs []PostCommitFunc
}

type Storable interface {
	BucketKey() []byte
}

type UserID uuid.UUID

func (id UserID) String() string {
	return uuid.UUID(id).String()
}

type Record[T Storable] struct {
	Data       T
	InsertedAt time.Time
	InsertedBy UserID
}

type ReadTx interface {
	ReadTx() readTx
	Buckets() map[string]Bucket
	Tx() *bbolt.Tx
}

type readTx struct {
	tx      *bbolt.Tx
	buckets map[string]Bucket
}

func (r readTx) ReadTx() readTx {
	return r
}

func (r readTx) Buckets() map[string]Bucket {
	return r.buckets
}

func (r readTx) Tx() *bbolt.Tx {
	return r.tx
}

type WriteTx interface {
	ReadTx
	WriteTx() writeTx
}

type writeTx struct {
	readTx
	events map[string]*collections.Set[Storable]
}

func (w writeTx) WriteTx() writeTx {
	return w
}

type ReadTxFunc func(tx ReadTx) error
type WriteTxFunc func(tx WriteTx) error

type Storage struct {
	db      *bbolt.DB
	buckets map[string]Bucket
}

func ensureBucketExists(tx WriteTx, buckets ...string) error {
	var bucket *bbolt.Bucket
	var err error
	for _, bucketName := range buckets {
		if bucket == nil {
			bucket, err = tx.Tx().CreateBucketIfNotExists([]byte(bucketName))
			if err != nil {
				return fmt.Errorf("ensure bucket exists %q: %w", bucketName, err)
			}
		} else {
			bucket, err = bucket.CreateBucketIfNotExists([]byte(bucketName))
			if err != nil {
				return fmt.Errorf("ensure bucket exists %q: %w", bucketName, err)
			}
		}
	}

	return nil
}

func storeEvent(tx WriteTx, bucket string, old, new Storable) error {
	wtx := tx.(*writeTx)
	set := wtx.events[bucket]
	if set == nil {
		set = collections.NewSet[Storable]()
		wtx.events[bucket] = set
	}
	set.Add(new)

	return nil
}

func runPreCommitFuncs[T Storable](tx WriteTx, b Bucket, data T, key []byte) error {
	if len(b.PreCommitFuncs) < 1 {
		return nil
	}

	old, err := Load[T](tx, b.Name, key)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}

	for _, f := range b.PreCommitFuncs {
		if err := f(tx, b.Name, old, data); err != nil {
			return fmt.Errorf("pre-commit trigger failed: type='%T': err=%w",
				data, err)
		}
	}

	return nil
}

func runPostCommitFuncs(b Bucket, changes *collections.Set[Storable]) {
	for _, f := range b.PostCommitFuncs {
		f(b.Name, changes.Slice())
	}
}

func New(ctx context.Context, db *bbolt.DB) *Storage {
	s := &Storage{
		db:      db,
		buckets: map[string]Bucket{},
	}

	go func() {
		tick := time.Tick(time.Hour)
		for {
			select {
			case <-tick:
				s.RunMaintenance()
			case <-ctx.Done():
				return
			}
		}
	}()

	return s
}

func Require(ctx context.Context, path string) *Storage {
	db, err := bbolt.Open(path, 0600, nil)
	if err != nil {
		log.Fatalf("failed to open bbolt DB %q: %v", path, err)
	}
	return New(ctx, db)
}

func (s *Storage) Close() error {
	return s.db.Close()
}

func (s *Storage) RegisterBucket(b Bucket) {
	b.PreCommitFuncs = append(b.PreCommitFuncs, storeEvent)
	s.buckets[b.Name] = b

	err := s.Write(func(tx WriteTx) error {
		return ensureBucketExists(tx, b.Name)
	})
	if err != nil {
		panic(err)
	}
}

func (s *Storage) Read(f ReadTxFunc) error {
	return s.db.View(func(btx *bbolt.Tx) error {
		tx := readTx{
			tx:      btx,
			buckets: s.buckets,
		}
		return f(&tx)
	})
}

func (s *Storage) Write(f WriteTxFunc) error {
	return s.db.Update(func(btx *bbolt.Tx) error {
		tx := writeTx{
			readTx: readTx{
				tx:      btx,
				buckets: s.buckets,
			},
			events: map[string]*collections.Set[Storable]{},
		}

		btx.OnCommit(func() {
			for bucketName, changes := range tx.events {
				bucket, ok := tx.buckets[bucketName]
				if !ok {
					panic(fmt.Errorf("update operation triggered for unknown bucket: bucket=%q", bucketName))
				}

				runPostCommitFuncs(bucket, changes)
			}
		})

		return f(&tx)
	})
}

type recordLite struct {
	InsertedAt time.Time
}

func deleteOldBucketRecords(tx WriteTx, parent Bucket, child []byte, now time.Time) error {
	if parent.Retention == 0 {
		return nil
	}

	bucket, err := getBucket(tx.Tx(), []byte(parent.Name), child)
	if err != nil {
		return err
	}

	i := 0
	cursor := bucket.Cursor()
	for k, v := cursor.Last(); k != nil; k, v = cursor.Prev() {
		i++
		if i <= int(parent.KeepRevisions) {
			continue
		}

		var rec recordLite
		if err := gob.NewDecoder(bytes.NewBuffer(v)).Decode(&rec); err != nil {
			return fmt.Errorf("decode value: bucket=%q, key=%q, err=%w",
				parent.Name, child, err)
		}

		if rec.InsertedAt.Add(parent.Retention).Before(now) {
			if err := bucket.Delete(k); err != nil {
				return fmt.Errorf("delete old records: err=%w", err)
			}
		}
	}

	return nil
}

func deleteOldRecords(s *Storage, b Bucket, now time.Time) error {
	name := []byte(b.Name)
	return s.Write(func(tx WriteTx) error {
		bucket, err := getBucket(tx.Tx(), name)
		if err != nil {
			return err
		}

		return bucket.ForEachBucket(func(key []byte) error {
			return deleteOldBucketRecords(tx, b, key, now)
		})
	})
}

func (s *Storage) RunMaintenance() {
	for _, b := range s.buckets {
		if err := deleteOldRecords(s, b, time.Now()); err != nil {
			log.Printf("failed to delete old records: bucket=%q, err=%s",
				b.Name, err)
		}
	}
}

func getBucketConf(buckets map[string]Bucket, key string) (Bucket, error) {
	conf, ok := buckets[key]
	if !ok {
		return Bucket{}, fmt.Errorf("bucket %q is not registered", key)
	}
	return conf, nil
}

func getBucket(tx *bbolt.Tx, buckets ...[]byte) (*bbolt.Bucket, error) {
	var bucket *bbolt.Bucket
	for _, bucketName := range buckets {
		if bucket == nil {
			bucket = tx.Bucket(bucketName)
		} else {
			bucket = bucket.Bucket(bucketName)
		}

		if bucket == nil {
			return nil, fmt.Errorf("bucket %q does not exist: %w",
				string(bucketName), ErrNotFound)
		}
	}

	return bucket, nil
}

func getBucketFor(tx *bbolt.Tx, bucket string, data Storable) (*bbolt.Bucket, error) {
	return getBucket(tx, []byte(bucket), data.BucketKey())
}

func Count(tx ReadTx, bucketName string) (uint, error) {
	bucket, err := getBucket(tx.Tx(), []byte(bucketName))
	if err != nil {
		return 0, err
	}

	return uint(bucket.Inspect().KeyN), nil
}

func Load[T Storable](tx ReadTx, bucketName string, key []byte) (T, error) {
	var res T
	bucket, err := getBucket(tx.Tx(), []byte(bucketName), key)
	if err != nil {
		return res, err
	}

	_, value := bucket.Cursor().Last()
	if value == nil {
		return res, fmt.Errorf("load: bucket=%q, key=%q, err=%w",
			bucketName, key, ErrNotFound)
	}

	var rec Record[T]
	if err := gob.NewDecoder(bytes.NewBuffer(value)).Decode(&rec); err != nil {
		return res, fmt.Errorf("decode value: bucket=%q, key=%q, err=%w",
			bucketName, key, err)
	}

	return rec.Data, nil
}

func LoadFunc[T Storable](tx ReadTx, bucketName string,
	f func(t T) bool) (T, error) {
	var res T
	bucket, err := getBucket(tx.Tx(), []byte(bucketName))
	if err != nil {
		return res, err
	}

	cursor := bucket.Cursor()
	for k, _ := cursor.First(); k != nil; k, _ = cursor.Next() {
		res, err = Load[T](tx, bucketName, k)
		if err != nil {
			return res, err
		}

		if f(res) {
			return res, nil
		}
	}

	return res, fmt.Errorf("load func: bucket=%q, err=%w",
		bucketName, ErrNotFound)
}

// LoadAt returns the most recent version of the record that was inserted at or
// before t. It returns ErrNotFound if no such version exists.
func LoadAt[T Storable](tx ReadTx, bucketName string, key []byte, t time.Time) (T, error) {
	var res T
	bucket, err := getBucket(tx.Tx(), []byte(bucketName), key)
	if err != nil {
		return res, err
	}

	cursor := bucket.Cursor()
	for k, value := cursor.Last(); k != nil; k, value = cursor.Prev() {
		var rec Record[T]
		if err := gob.NewDecoder(bytes.NewBuffer(value)).Decode(&rec); err != nil {
			return res, fmt.Errorf("decode value: bucket=%q, key=%q, err=%w",
				bucketName, key, err)
		}

		if !rec.InsertedAt.After(t) {
			return rec.Data, nil
		}
	}

	return res, fmt.Errorf("load at: bucket=%q, key=%q, time=%q, err=%w",
		bucketName, key, t, ErrNotFound)
}

// Records returns the full version history of a record, ordered from oldest to
// newest, limited to versions inserted at or before t.
func Records[T Storable](tx ReadTx, bucketName string, key []byte, t time.Time) ([]Record[T], error) {
	bucket, err := getBucket(tx.Tx(), []byte(bucketName), key)
	if err != nil {
		return nil, err
	}

	records := make([]Record[T], 0, 10)
	cursor := bucket.Cursor()
	for k, value := cursor.First(); k != nil; k, value = cursor.Next() {
		var rec Record[T]
		if err := gob.NewDecoder(bytes.NewBuffer(value)).Decode(&rec); err != nil {
			return nil, fmt.Errorf("decode value: bucket=%q, key=%q, err=%w",
				bucketName, key, err)
		}

		// Records are stored in insertion (and thus chronological) order, so we
		// can stop as soon as we pass t.
		if rec.InsertedAt.After(t) {
			break
		}
		records = append(records, rec)
	}

	return records, nil
}

func ListAll[T Storable](tx ReadTx, bucketName string) ([]T, error) {
	results := make([]T, 0, 10)
	bucket, err := getBucket(tx.Tx(), []byte(bucketName))
	if err != nil {
		return nil, err
	}

	err = bucket.ForEachBucket(func(id []byte) error {
		data, err := Load[T](tx, bucketName, id)
		if err != nil {
			return err
		}
		results = append(results, data)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("list all: %w", err)
	}

	return results, nil
}

func ListFunc[T Storable](tx ReadTx, bucketName string,
	f func(t T) bool) ([]T, error) {
	results := make([]T, 0, 10)
	bucket, err := getBucket(tx.Tx(), []byte(bucketName))
	if err != nil {
		return nil, err
	}

	err = bucket.ForEachBucket(func(id []byte) error {
		data, err := Load[T](tx, bucketName, id)
		if err != nil {
			return err
		}

		if f(data) {
			results = append(results, data)
		}

		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("list func: %w", err)
	}

	return results, nil
}

func Store[T Storable](tx WriteTx, bucketName string, data T, user UserID) error {
	bucketConf, err := getBucketConf(tx.Buckets(), bucketName)
	if err != nil {
		return err
	}

	key := data.BucketKey()
	if err := ensureBucketExists(tx, bucketName, string(key)); err != nil {
		return fmt.Errorf("ensure bucket exists for '%T': %w", data, err)
	}

	bucket, err := getBucketFor(tx.Tx(), bucketName, data)
	if err != nil {
		return err
	}

	if err := runPreCommitFuncs(tx, bucketConf, data, key); err != nil {
		return err
	}

	seq, err := bucket.NextSequence()
	if err != nil {
		return fmt.Errorf("store next sequence: bucket=%q, key=%q, err=%w",
			bucketName, key, err)
	}
	id := itob(seq)

	buffer := bytes.Buffer{}
	rec := Record[T]{
		Data:       data,
		InsertedAt: time.Now(),
		InsertedBy: user,
	}
	if err := gob.NewEncoder(&buffer).Encode(rec); err != nil {
		return fmt.Errorf("encode value: bucket=%q, key=%q, err=%w",
			bucketName, key, err)
	}

	if err := bucket.Put(id, buffer.Bytes()); err != nil {
		return fmt.Errorf("persist value: bucket=%q, key=%q, err=%w",
			bucketName, key, err)
	}

	return nil
}

var (
	cdcChan        = make(chan Storable)
	cdcSubscribers = map[reflect.Type][]chan Storable{}
)

func CDC(bucket string, changes []Storable) {
	for _, c := range changes {
		cdcChan <- c
	}
}

// CDC worker
func cdcFanout() {
	for change := range cdcChan {
		typ := reflect.TypeOf(change)
		for _, sub := range cdcSubscribers[typ] {
			sub <- change
		}
	}
}

func cdcSubscribe[T Storable]() <-chan Storable {
	var data T
	typ := reflect.TypeOf(data)

	// TODO: Mutex and stuff
	subs := cdcSubscribers[typ]
	ch := make(chan Storable)
	cdcSubscribers[typ] = append(subs, ch)

	return ch
}

func cdcUnsubscribe[T Storable](ch <-chan Storable) {
	var data T
	typ := reflect.TypeOf(data)

	subs := cdcSubscribers[typ]
	subs = slices.DeleteFunc(subs, func(c chan Storable) bool {
		return c == ch
	})
	cdcSubscribers[typ] = subs
}

// Post commit hook -> fan out
// fan out -> subscribers

func OnChangeFunc[T Storable](ctx context.Context, state T, filter func(new T) bool, f func(state, new T) (T, error)) error {
	var (
		data     T
		dataChan = cdcSubscribe[T]()
		err      error
	)
	defer cdcUnsubscribe[T](dataChan)

	if _, err := f(state, state); err != nil {
		return err
	}

	for {
		select {
		case new := <-dataChan:
			data = new.(T)
			if !filter(data) {
				// Another entity we don't care about.
				continue
			}

			state, err = f(state, data)
			if err != nil {
				return err
			}
		case <-ctx.Done():
			return nil
		}
	}
}

func OnChange[T Storable](ctx context.Context, state T, f func(state, new T) (T, error)) error {
	return OnChangeFunc(ctx, state, func(new T) bool {
		return bytes.Equal(state.BucketKey(), new.BucketKey())
	}, f)
}
