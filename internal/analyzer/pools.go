package analyzer

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"go.mongodb.org/mongo-driver/v2/mongo"
)

const sourcePoolSize = 4
const maxSourcePools = 16

type poolEntry[T any] struct {
	value T
	inUse int
	last  time.Time
	slots chan struct{}
}

type sourcePools[T any] struct {
	mu      sync.Mutex
	entries map[[32]byte]*poolEntry[T]
	close   func(T)
	size    int
}

func sourceKey(request inspection) [32]byte {
	request.Config.Sample = false
	data, _ := json.Marshal(request)
	return sha256.Sum256(data)
}

func (p *sourcePools[T]) acquire(ctx context.Context, request inspection, open func() (T, error)) (T, func(), error) {
	var zero T
	if err := ctx.Err(); err != nil {
		return zero, nil, err
	}
	key := sourceKey(request)
	p.mu.Lock()
	if p.entries == nil {
		p.entries = make(map[[32]byte]*poolEntry[T])
	}
	entry := p.entries[key]
	if entry == nil {
		if len(p.entries) >= maxSourcePools {
			var oldest *poolEntry[T]
			var evict [32]byte
			for id, item := range p.entries {
				if item.inUse == 0 && (oldest == nil || item.last.Before(oldest.last)) {
					oldest, evict = item, id
				}
			}
			if oldest == nil {
				p.mu.Unlock()
				return zero, nil, errors.New("all source connection pools are busy")
			}
			delete(p.entries, evict)
			p.close(oldest.value)
		}
		value, err := open()
		if err != nil {
			p.mu.Unlock()
			return zero, nil, err
		}
		size := p.size
		if size == 0 {
			size = sourcePoolSize
		}
		entry = &poolEntry[T]{value: value, slots: make(chan struct{}, size)}
		p.entries[key] = entry
	}
	entry.inUse++
	p.mu.Unlock()

	done := func() {
		p.mu.Lock()
		entry.inUse--
		entry.last = time.Now()
		p.mu.Unlock()
	}
	select {
	case entry.slots <- struct{}{}:
	default:
		start := time.Now()
		metrics.poolWaits.Add(1)
		select {
		case entry.slots <- struct{}{}:
		case <-ctx.Done():
			metrics.poolWaitNS.Add(time.Since(start).Nanoseconds())
			done()
			return zero, nil, ctx.Err()
		}
		metrics.poolWaitNS.Add(time.Since(start).Nanoseconds())
	}
	if err := ctx.Err(); err != nil {
		<-entry.slots
		done()
		return zero, nil, err
	}
	return entry.value, func() { <-entry.slots; done() }, nil
}

var sqlPools = sourcePools[*sql.DB]{close: func(db *sql.DB) { _ = db.Close() }}

type sqlitePool struct {
	name string
	db   *sql.DB
}

var sqlitePools = sourcePools[sqlitePool]{size: 1, close: func(source sqlitePool) { _ = source.db.Close() }}
var mongoPools = sourcePools[*mongo.Client]{close: func(client *mongo.Client) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_ = client.Disconnect(ctx)
}}

func leaseSQL(ctx context.Context, request inspection) (*sql.DB, func(), error) {
	return sqlPools.acquire(ctx, request, func() (*sql.DB, error) {
		db, err := openRelational(request)
		if err != nil {
			return nil, err
		}
		db.SetMaxOpenConns(sourcePoolSize)
		db.SetMaxIdleConns(2)
		db.SetConnMaxIdleTime(2 * time.Minute)
		db.SetConnMaxLifetime(15 * time.Minute)
		return db, nil
	})
}

func leaseMongo(ctx context.Context, config connection) (*mongo.Client, func(), error) {
	return mongoPools.acquire(ctx, inspection{Engine: "mongodb", Config: config}, func() (*mongo.Client, error) {
		return openMongo(config)
	})
}

func leaseSQLite(ctx context.Context, request inspection) (string, *sql.DB, func(), error) {
	if request.Engine != "sqlite" {
		name, db, err := openSQLite(ctx, request)
		if err != nil {
			return "", nil, nil, err
		}
		return name, db, func() { _ = db.Close() }, nil
	}
	source, release, err := sqlitePools.acquire(ctx, request, func() (sqlitePool, error) {
		name, db, err := openSQLite(ctx, request)
		if err != nil {
			return sqlitePool{}, err
		}
		// Release the file handle after use so SQLite files can be replaced on Windows.
		db.SetMaxIdleConns(0)
		return sqlitePool{name: name, db: db}, nil
	})
	return source.name, source.db, release, err
}
